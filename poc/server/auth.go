package server

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ---------- auth ----------

// APIKey derives the bearer token from the WebUI credentials.
func APIKey(username, password string) string {
	sum := md5.Sum([]byte(fmt.Sprintf("token%s%s+-*/", username, password)))
	return hex.EncodeToString(sum[:])[8:24]
}

func (s *Server) apiToken(username, password string) string {
	return APIKey(username, password)
}

// derivedAPIToken recomputes the bearer token on every call so the in-process
// MCP client keeps working after the WebUI credentials change.
func (s *Server) derivedAPIToken() string {
	username, password := s.store.WebUI()
	return s.apiToken(username, password)
}

func (s *Server) sessionValue(username, password string) string {
	expiry := time.Now().Add(31 * 24 * time.Hour).Unix()
	payload := strconv.FormatInt(expiry, 10)
	mac := hmac.New(sha256.New, []byte("qas-session-v1|"+username+"|"+password))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) validSession(value, username, password string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 2 {
		return false
	}
	expiry, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > expiry {
		return false
	}
	mac := hmac.New(sha256.New, []byte("qas-session-v1|"+username+"|"+password))
	mac.Write([]byte(parts[0]))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(parts[1]))
}

// authState 把"没通过鉴权"拆成三种情况，因为它们的处理方式完全不同：
//
//   - authNotReady：配置里的 WebUI 账号还没写全（首次启动 / 正在初始化）。
//     这不是凭据问题，回 401 会被当成"token 失效"，应该回 503 让客户端重试。
//   - authMissing：请求根本没带凭据（客户端没配 Authorization，或 Cookie
//     没带上）。回一句"未登录"用户会以为自己密码错了，得点明缺什么。
//   - authInvalid：带了凭据但不匹配（改过 WebUI 密码、token 抄错、会话过期）。
type authState int

const (
	authOK authState = iota
	authNotReady
	authMissing
	authInvalid
)

func (s *Server) authState(r *http.Request) authState {
	username, password := s.store.WebUI()
	if username == "" || password == "" {
		// 首次启动时 ensureDefaults 一定会补上；真拿到空值时说明配置还没落定。
		return authNotReady
	}
	expected := []byte(s.apiToken(username, password))
	presented := false
	if token := r.URL.Query().Get("token"); token != "" {
		presented = true
		if subtle.ConstantTimeCompare([]byte(token), expected) == 1 {
			return authOK
		}
	}
	if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
		presented = true
		if subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(header, "Bearer ")), expected) == 1 {
			return authOK
		}
	}
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		presented = true
		if s.validSession(cookie.Value, username, password) {
			return authOK
		}
	}
	if presented {
		return authInvalid
	}
	return authMissing
}

func (s *Server) authenticated(r *http.Request) bool {
	return s.authState(r) == authOK
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch s.authState(r) {
		case authOK:
			next(w, r)
		case authNotReady:
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusServiceUnavailable, "服务正在初始化：配置里还没有 WebUI 账号密码，请稍后重试")
		case authMissing:
			writeError(w, http.StatusUnauthorized, "未登录：请求没有带凭据（Authorization: Bearer <token>，或先 POST /api/login 拿会话 Cookie）")
		default:
			writeError(w, http.StatusUnauthorized, "凭证无效：API token 与本机 WebUI 账号不匹配（改过 WebUI 密码后需要在客户端更新 token，会话过期请重新登录）")
		}
	}
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	username, _ := s.store.WebUI()
	auth := s.authenticated(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"authenticated": auth,
		"username":      username,
		"version":       s.opts.Version,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	username, password := s.store.WebUI()
	userOK := subtle.ConstantTimeCompare([]byte(request.Username), []byte(username)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(request.Password), []byte(password)) == 1
	if username == "" || password == "" || !userOK || !passOK {
		s.logger.Printf("WebUI 登录失败: 用户=%s 来自=%s", request.Username, r.RemoteAddr)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    s.sessionValue(username, password),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
		MaxAge:   31 * 24 * 3600,
	})
	s.logger.Printf("WebUI 登录成功: 用户=%s 来自=%s", username, r.RemoteAddr)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"token":    s.apiToken(username, password),
		"username": username,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "version": s.opts.Version})
}
