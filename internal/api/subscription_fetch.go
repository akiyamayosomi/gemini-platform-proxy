package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

const (
	subscriptionFormatTimeout = 14 * time.Second
	subscriptionBrowserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	maxSubscriptionBodyBytes  = 10 << 20 // 10 MiB 订阅响应体硬上限
	maxSubscriptionRedirects  = 3
)

var (
	errSubscriptionNoNodes = errors.New("订阅没有可识别的节点，保留原节点")
	errSubscriptionSSRF    = errors.New("禁止拉取内网、回环、链路本地或保留地址的订阅")

	// allowLoopbackSubscriptionForTest 仅供包内本地 httptest.NewServer 订阅单元测试开启；
	// 生产环境恒为 false，严格拦截所有回环与内网目标。
	allowLoopbackSubscriptionForTest bool

	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

func validateSubscriptionTargetIP(ip netip.Addr) error {
	if !ip.IsValid() {
		return errSubscriptionSSRF
	}
	ip = ip.Unmap()
	if ip.IsLoopback() {
		if allowLoopbackSubscriptionForTest {
			return nil
		}
		return errSubscriptionSSRF
	}
	if ip.IsUnspecified() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		cgnatPrefix.Contains(ip) {
		return errSubscriptionSSRF
	}
	if ip.Is4() {
		v4 := ip.As4()
		// 0.0.0.0/8 ("this network") & 255.255.255.255 broadcast
		if v4[0] == 0 || (v4[0] == 255 && v4[1] == 255 && v4[2] == 255 && v4[3] == 255) {
			return errSubscriptionSSRF
		}
	}
	return nil
}

func validateSubscriptionURL(ctx context.Context, rawURL string) (*url.URL, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil, errors.New("订阅地址须为 HTTP/HTTPS URL")
	}
	host := strings.TrimSpace(parsedURL.Hostname())
	if host == "" {
		return nil, errors.New("订阅地址主机无效")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if err := validateSubscriptionTargetIP(addr); err != nil {
			return nil, err
		}
		return parsedURL, nil
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if (lower == "localhost" || strings.HasSuffix(lower, ".localhost")) && !allowLoopbackSubscriptionForTest {
		return nil, errSubscriptionSSRF
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", host)
	if err == nil {
		for _, ip := range ips {
			if err := validateSubscriptionTargetIP(ip); err != nil {
				return nil, err
			}
		}
	}
	return parsedURL, nil
}

func subscriptionDialControl(_ string, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		host, _, splitErr := net.SplitHostPort(address)
		if splitErr != nil {
			return errSubscriptionSSRF
		}
		addr, parseErr := netip.ParseAddr(strings.Trim(host, "[]"))
		if parseErr != nil {
			return errSubscriptionSSRF
		}
		return validateSubscriptionTargetIP(addr)
	}
	return validateSubscriptionTargetIP(ap.Addr())
}

func newSafeSubscriptionHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
		Control:   subscriptionDialControl,
	}
	tr := &http.Transport{
		Proxy:                 nil, // 显式直连并由 Control 钩子校验内核真实目标 IP，防 DNS Rebinding
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxSubscriptionRedirects {
				return errors.New("订阅重定向次数超过上限")
			}
			if _, err := validateSubscriptionURL(req.Context(), req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

func (adm *AdminHandler) fetchSubscriptionNodes(ctx context.Context, rawURL string) ([]exitpool.Node, error) {
	rawURL = strings.TrimSpace(rawURL)
	if _, err := validateSubscriptionURL(ctx, rawURL); err != nil {
		return nil, err
	}
	client := newSafeSubscriptionHTTPClient(subscriptionFormatTimeout)
	defer client.CloseIdleConnections()
	seenBodies := make(map[[32]byte]bool)
	seenNodes := make(map[string]bool)
	seenOutboundOptions := make(map[string]bool)
	var nodes []exitpool.Node
	var failures []string
	fetch := func(label, agent string) {
		if ctx.Err() != nil {
			return
		}
		formatCtx, cancel := context.WithTimeout(ctx, subscriptionFormatTimeout)
		defer cancel()
		data, err := adm.fetchSubscriptionData(formatCtx, client, rawURL, agent)
		if err != nil {
			failures = append(failures, label+" "+err.Error())
			return
		}
		digest := sha256.Sum256(data)
		if seenBodies[digest] {
			return
		}
		seenBodies[digest] = true
		for _, node := range adm.deps.Imports.Parse(string(data)) {
			key := adm.probeIdentity(node.RawURI)
			if seenNodes[key] {
				continue
			}
			seenNodes[key] = true
			if adm.deps.IR != nil {
				parsed, err := adm.deps.IR.GetOrParse(node.RawURI)
				if err == nil {
					if optionsKey, ok := transport.OutboundOptionsIdentity(parsed); ok {
						if seenOutboundOptions[optionsKey] {
							continue
						}
						seenOutboundOptions[optionsKey] = true
					}
				}
			}
			nodes = append(nodes, node)
		}
	}
	fetch("v2rayN", "v2rayN")
	fetch("Mihomo", "mihomo (Clash.Meta)")
	fetch("Xray", "Xray")
	if len(nodes) == 0 {
		fetch("浏览器", subscriptionBrowserAgent)
	}
	if len(nodes) > 0 {
		return nodes, nil
	}
	if len(seenBodies) > 0 {
		return nil, errSubscriptionNoNodes
	}
	if len(failures) > 0 {
		return nil, fmt.Errorf("订阅没有可识别的节点，保留原节点（%s）", strings.Join(failures, "；"))
	}
	return nil, errSubscriptionNoNodes
}

func (adm *AdminHandler) fetchSubscriptionData(ctx context.Context, client *http.Client, rawURL, agent string) ([]byte, error) {
	if _, err := validateSubscriptionURL(ctx, rawURL); err != nil {
		return nil, err
	}
	hasEntryProxy := adm.dialer() != nil && adm.dialer().GetNextEntrySocksAddr() != ""
	if hasEntryProxy && adm.vc != nil && adm.vc.Net() != nil {
		proxyCtx, cancel := context.WithTimeout(ctx, subscriptionFormatTimeout/2)
		data, err := fetchSubscriptionDataViaProxy(proxyCtx, adm.vc.Net(), rawURL, agent)
		cancel()
		if err == nil {
			return data, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("构造订阅请求失败")
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept", "*/*")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errSubscriptionSSRF) {
			return nil, errSubscriptionSSRF
		}
		if ctx.Err() != nil {
			return nil, errors.New("拉取超时或已取消")
		}
		return nil, errors.New("连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBodyBytes+1))
	if err != nil {
		return nil, errors.New("读取订阅响应失败")
	}
	if len(data) > maxSubscriptionBodyBytes {
		return nil, errors.New("订阅响应超过 10MB 上限")
	}
	return data, nil
}

func fetchSubscriptionDataViaProxy(ctx context.Context, netClient *transport.NetworkClient, rawURL, agent string) ([]byte, error) {
	if _, err := validateSubscriptionURL(ctx, rawURL); err != nil {
		return nil, err
	}
	sess, err := netClient.CreateSession(int(subscriptionFormatTimeout.Seconds()), "", "admin-fetch-sub")
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	header := transport.Header{"user-agent": {agent}, "accept": {"*/*"}}
	status, data, err := sess.DoAndReadLimited(ctx, http.MethodGet, rawURL, header, nil, maxSubscriptionBodyBytes)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", status)
	}
	return data, nil
}
