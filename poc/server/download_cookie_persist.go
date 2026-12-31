package server

import "encoding/json"

// persistCookie updates only the exact primary account that was refreshed. A
// concurrent user edit or newer refresh wins; an older completion never
// overwrites it. Cookie values are never logged.
func (s *Server) persistCookie(oldCookie, newCookie string) {
	if oldCookie == "" || newCookie == "" || oldCookie == newCookie {
		return
	}
	s.cookiePersistMu.Lock()
	defer s.cookiePersistMu.Unlock()
	cookies := s.store.Cookies()
	index := -1
	for position, cookie := range cookies {
		if cookie == oldCookie {
			index = position
			break
		}
	}
	if index < 0 {
		return
	}
	updated := append([]string(nil), cookies...)
	updated[index] = newCookie
	raw, err := json.Marshal(updated)
	if err != nil {
		s.logger.Printf("Cookie 已续签，但序列化配置失败")
		return
	}
	if err := s.store.Update(map[string]json.RawMessage{"cookie": raw}); err != nil {
		s.logger.Printf("Cookie 已续签，但写回配置失败: %v", err)
		return
	}
	s.logger.Printf("Cookie 已续签并写回配置（账号 %d）", index+1)
}

func (s *Server) syncDownloadSessionCookie() {
	cookies := s.store.Cookies()
	if len(cookies) > 0 {
		s.downloads.setSessionCookie(cookies[0])
	}
}
