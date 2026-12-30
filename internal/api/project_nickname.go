package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *Server) bindProjectNickname(w http.ResponseWriter, r *http.Request) {
	ps := s.mw.cfg.PublicService()
	if !ps.NicknameBindingEnabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	mediaType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(mediaType), "application/json") {
		writeJSON(w, 415, adminErr("请使用 JSON 格式提交请求"))
		return
	}
	var input struct {
		Bundle   string `json:"bundle"`
		Nickname string `json:"nickname"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writeJSON(w, http.StatusBadRequest, adminErr("请求参数格式无效"))
		return
	}
	input.Bundle = strings.TrimSpace(input.Bundle)
	if input.Bundle == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少加密凭据包"))
		return
	}
	if s.mw.keys != nil && s.mw.keys.ValidateKey(input.Bundle) {
		writeJSON(w, http.StatusForbidden, adminErr("服务密钥不能用于公共昵称绑定"))
		return
	}
	if !strings.HasPrefix(input.Bundle, credentialBundlePrefix) {
		writeJSON(w, http.StatusUnauthorized, adminErr("请使用 /credentials 页面生成的代理密码"))
		return
	}
	bundle, err := openCredentialBundle(ps.PrivateKey, input.Bundle)
	if err != nil {
		if errors.Is(err, errCredentialBundleAuth) {
			writeJSON(w, http.StatusUnauthorized, adminErr(err.Error()))
		} else {
			writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
		}
		return
	}
	input.Nickname = strings.TrimSpace(input.Nickname)
	if utf8.RuneCountInString(input.Nickname) > 32 || strings.IndexFunc(input.Nickname, unicode.IsControl) >= 0 {
		writeJSON(w, 400, adminErr("昵称最多 32 个字符，且不能包含控制字符"))
		return
	}
	var discordUserID string
	if ps.DiscordAuth.Enabled && s.discordAuth != nil {
		authState := s.discordAuth.resolveBrowserState(nil, r, ps, "/credentials", false, false, false)
		if authState.Verified && authState.User != nil {
			discordUserID = authState.User.ID
		} else if bundle.DiscordPass != "" {
			if verified, passErr := s.discordAuth.verifyPassLocal(r.Context(), bundle.DiscordPass, ps.DiscordAuth); passErr == nil {
				discordUserID = verified.UserID
			} else if ps.DiscordAuth.RequireOnNicknameBinding {
				writeJSON(w, passErr.HTTPStatus, adminErr(passErr.Message))
				return
			}
		} else if ps.DiscordAuth.RequireOnNicknameBinding {
			status := http.StatusUnauthorized
			if authState.ReasonCode == "banned" {
				status = http.StatusForbidden
			}
			msg := authState.Reason
			if msg == "" {
				msg = "绑定昵称前请先完成 Discord 社区身份验证"
			}
			writeJSON(w, status, adminErr(msg))
			return
		}
	}
	account := bundle.Accounts[0]
	store := s.admin.deps.Stats
	pool := s.activePublicPool(ps)
	if pool == nil || store == nil || !s.mw.cfg.ExpressSettings().Enabled {
		writeJSON(w, 503, adminErr("昵称认证暂不可用"))
		return
	}
	select {
	case s.nicknameSlots <- struct{}{}:
		defer func() { <-s.nicknameSlots }()
	default:
		writeJSON(w, 429, adminErr("认证繁忙，请稍后重试"))
		return
	}
	ctx, release, admitted := s.update.admit(r.Context())
	if !admitted {
		writeJSON(w, 503, adminErr("服务正在更新，请稍后重试"))
		return
	}
	defer release()
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	enc := json.NewEncoder(w)
	send := func(event map[string]any) {
		if enc.Encode(event) == nil {
			_ = http.NewResponseController(w).Flush()
		}
	}
	ok := pool.VerifyProject(ctx, account.ProjectID, account.Key, func(attempt int) {
		send(map[string]any{"attempt": attempt})
	})
	if ok && ctx.Err() == nil {
		saveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := store.SetProjectNicknameWithDiscord(saveCtx, account.ProjectID, input.Nickname, discordUserID)
		cancel()
		ok = err == nil
		if ok {
			s.status.invalidateNicknames()
		}
	} else {
		ok = false
	}
	send(map[string]any{"ok": ok})
}
