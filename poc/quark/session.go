package quark

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const (
	webSessionMemberURL        = BaseURL + "/1/clouddrive/member?pr=ucpro&fr=pc&uc_param_str=&sys=pc&ve=2&fetch_subscribe=true"
	webSessionConfigURL        = BaseURL + "/1/clouddrive/config?pr=ucpro&fr=pc&uc_param_str="
	webSessionClientVersionURL = "https://pan.quark.cn/api/client_version?fr=pc&platform=pc"
)

type cookiePair struct {
	name  string
	value string
}

func parseCookiePairs(header string) []cookiePair {
	var out []cookiePair
	for _, part := range strings.Split(header, ";") {
		pair := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(pair) != 2 || strings.TrimSpace(pair[0]) == "" {
			continue
		}
		out = append(out, cookiePair{name: strings.TrimSpace(pair[0]), value: pair[1]})
	}
	return out
}

func cookiePairsHeader(pairs []cookiePair) string {
	parts := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		parts = append(parts, pair.name+"="+pair.value)
	}
	return strings.Join(parts, "; ")
}

// HasCookie reports whether a cookie header contains name.
func HasCookie(cookie, name string) bool {
	for _, pair := range parseCookiePairs(cookie) {
		if strings.EqualFold(pair.name, name) {
			return true
		}
	}
	return false
}

// HasPuus reports whether cookie carries a web session __puus.
func HasPuus(cookie string) bool { return HasCookie(cookie, "__puus") }

// MergeCookies merges cookie headers; later entries win for duplicate names.
func MergeCookies(base string, updates ...string) string {
	pairs := parseCookiePairs(base)
	index := make(map[string]int, len(pairs))
	for position, pair := range pairs {
		index[strings.ToLower(pair.name)] = position
	}
	for _, update := range updates {
		for _, pair := range parseCookiePairs(update) {
			key := strings.ToLower(pair.name)
			if position, ok := index[key]; ok {
				pairs[position].value = pair.value
				continue
			}
			index[key] = len(pairs)
			pairs = append(pairs, pair)
		}
	}
	return cookiePairsHeader(pairs)
}

// StripCookieKeys removes the named cookie keys (case-insensitive).
func StripCookieKeys(cookie string, keys ...string) string {
	remove := make(map[string]bool, len(keys))
	for _, key := range keys {
		remove[strings.ToLower(strings.TrimSpace(key))] = true
	}
	pairs := parseCookiePairs(cookie)
	out := make([]cookiePair, 0, len(pairs))
	for _, pair := range pairs {
		if !remove[strings.ToLower(pair.name)] {
			out = append(out, pair)
		}
	}
	return cookiePairsHeader(out)
}

// RefreshWebSession strips __puus, asks Quark for rolling web session cookies,
// and returns the merged cookie plus a sanitized diagnostic. It uses a cloned
// HTTP client and private Jar so the caller's cookie state is never mutated.
func RefreshWebSession(ctx context.Context, httpClient *http.Client, cookie string) (string, error) {
	base := StripCookieKeys(cookie, "__puus")
	jar, err := cookiejar.New(nil)
	if err != nil {
		return base, errors.New("创建网页会话 Cookie Jar 失败")
	}
	client := &http.Client{Timeout: 20 * time.Second}
	if httpClient != nil {
		client.Transport = httpClient.Transport
		if httpClient.Timeout > 0 {
			client.Timeout = httpClient.Timeout
		}
	}
	client.Jar = jar
	seedWebSessionCookies(jar, base)
	refreshed, err := refreshWebSessionSteps(ctx, client, base)
	if refreshed == base {
		return cookie, err
	}
	return refreshed, err
}

func seedWebSessionCookies(jar http.CookieJar, header string) {
	pairs := parseCookiePairs(header)
	var roots []string
	roots = append(roots, BaseURL+"/", "https://pan.quark.cn/")
	for _, rawURL := range roots {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		cookies := make([]*http.Cookie, 0, len(pairs))
		for _, pair := range pairs {
			cookies = append(cookies, &http.Cookie{Name: pair.name, Value: pair.value, Path: "/"})
		}
		jar.SetCookies(parsed, cookies)
	}
}

func refreshWebSessionSteps(ctx context.Context, client *http.Client, current string) (string, error) {
	steps := make([]struct {
		name string
		url  string
	}, 0, 3)
	steps = append(steps,
		struct {
			name string
			url  string
		}{"member", webSessionMemberURL},
		struct {
			name string
			url  string
		}{"config", webSessionConfigURL},
		struct {
			name string
			url  string
		}{"client_version", webSessionClientVersionURL},
	)
	var failures []string
	for _, step := range steps {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, step.url, nil)
		if err != nil {
			failures = append(failures, step.name+": 构造请求失败")
			continue
		}
		request.Header.Set("User-Agent", userAgent)
		request.Header.Set("Accept", "application/json, text/plain, */*")
		response, err := client.Do(request)
		if err != nil {
			failures = append(failures, step.name+": 请求失败")
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		_ = response.Body.Close()
		updates := responseCookieHeader(request.URL, response.Cookies())
		if updates != "" {
			current = MergeCookies(current, updates)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			failures = append(failures, fmt.Sprintf("%s: HTTP %d", step.name, response.StatusCode))
		}
	}
	if len(failures) > 0 {
		return current, errors.New(strings.Join(failures, "；"))
	}
	if !HasPuus(current) {
		return current, errors.New("网页会话续签未返回 __puus")
	}
	return current, nil
}

func responseCookieHeader(requestURL *url.URL, cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		if cookie == nil || cookie.Name == "" {
			continue
		}
		domain := cookie.Domain
		if domain == "" && requestURL != nil {
			domain = requestURL.Hostname()
		}
		if !isQuarkHost(domain) {
			continue
		}
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

func isQuarkHost(host string) bool {
	host = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == "quark.cn" || strings.HasSuffix(host, ".quark.cn")
}
