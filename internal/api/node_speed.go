package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

const (
	nodeConnectivityURL       = "https://www.gstatic.com/generate_204"
	nodeSpeedURL              = "https://speed.cloudflare.com/__down"
	nodeSpeedThreshold        = 1.0 // MB/s, 1 MB = 1,000,000 bytes
	nodeSpeedFirstBytes       = 2_000_000
	nodeSpeedRetestBytes      = 5_000_000
	nodeSpeedParallel         = 8
	nodeSpeedFirstByteTimeout = 5 * time.Second
	nodeSpeedBodyTimeout      = 8 * time.Second
	nodeSpeedSampleTimeout    = nodeSpeedFirstByteTimeout + nodeSpeedBodyTimeout
)

var (
	nodeDownloadSlots  = make(chan struct{}, nodeSpeedParallel)
	errNodeSpeedSource = errors.New("测速源返回异常")
)

func defaultConnectivityProbe(ctx context.Context, sess *transport.Session) error {
	return probeConnectivityURL(ctx, sess, nodeConnectivityURL)
}

func probeConnectivityURL(ctx context.Context, sess *transport.Session, targetURL string) error {
	resp, err := sess.Do(ctx, http.MethodGet, targetURL, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func verifyNode(ctx context.Context, deps ServerDeps, sess *transport.Session, probeTimeout time.Duration) (float64, error) {
	closeSession := sync.OnceFunc(sess.Close)
	stop := context.AfterFunc(ctx, closeSession)
	defer stop()
	defer closeSession()

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	probe := deps.ConnectivityProbe
	if probe == nil {
		probe = defaultConnectivityProbe
	}
	err := probe(probeCtx, sess)
	probeErr := probeCtx.Err()
	cancel()
	if err != nil {
		return 0, fmt.Errorf("连通性探测失败: %w", err)
	}
	if probeErr != nil {
		return 0, fmt.Errorf("连通性探测失败: %w", probeErr)
	}

	select {
	case nodeDownloadSlots <- struct{}{}:
		defer func() { <-nodeDownloadSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	measure := deps.NodeDownload
	if measure == nil {
		measure = measureCloudflareDownload
	}
	rate, err := measure(ctx, sess, nodeSpeedFirstBytes)
	if err == nil && rate >= 0.8 && rate <= nodeSpeedThreshold {
		rate, err = measure(ctx, sess, nodeSpeedRetestBytes)
	}
	if err == nil && rate < nodeSpeedThreshold {
		err = fmt.Errorf("下载 %.2f MB/s，低于 1 MB/s", rate)
	}
	return rate, err
}

func measureCloudflareDownload(parent context.Context, sess *transport.Session, size int64) (float64, error) {
	return measureDownloadSample(parent, sess, nodeSpeedURL+"?bytes="+strconv.FormatInt(size, 10), size)
}

func measureDownloadSample(parent context.Context, sess *transport.Session, sampleURL string, size int64) (float64, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	firstByteTimer := time.AfterFunc(nodeSpeedFirstByteTimeout, cancel)
	defer firstByteTimer.Stop()
	resp, err := sess.Do(ctx, http.MethodGet, sampleURL,
		transport.Header{"Accept-Encoding": {"identity"}}, nil)
	if err != nil {
		return 0, fmt.Errorf("测速下载连接失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%w: HTTP %d", errNodeSpeedSource, resp.StatusCode)
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return 0, fmt.Errorf("%w: 响应启用了压缩", errNodeSpeedSource)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return 0, fmt.Errorf("%w: 响应长度不匹配", errNodeSpeedSource)
	}
	var first [1]byte
	if _, err := io.ReadFull(resp.Body, first[:]); err != nil {
		return 0, fmt.Errorf("测速下载未收到首字节: %w", err)
	}
	if !firstByteTimer.Stop() {
		return 0, errors.New("测速下载首字节超时")
	}

	start := time.Now()
	bodyTimer := time.AfterFunc(nodeSpeedBodyTimeout, cancel)
	defer bodyTimer.Stop()
	n, err := io.CopyN(io.Discard, resp.Body, size-1)
	if err != nil {
		if parent.Err() == nil && ctx.Err() != nil {
			return 0, errors.New("测速下载超时，未达到 1 MB/s")
		}
		return 0, fmt.Errorf("测速下载中断: %w", err)
	}
	return float64(n) / time.Since(start).Seconds() / 1_000_000, nil
}
