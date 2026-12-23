package handlers

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	cdnCacheEntries    = 256
	cdnDefaultLifetime = time.Minute
	cdnMaximumLifetime = 24 * time.Hour
)

func cdnCacheControl(headers http.Header) map[string]string {
	directives := make(map[string]string)
	for _, line := range headers.Values("Cache-Control") {
		for _, raw := range strings.Split(line, ",") {
			name, value, _ := strings.Cut(raw, "=")
			name = strings.ToLower(strings.TrimSpace(name))
			if _, duplicate := directives[name]; duplicate {
				directives[name] = ""
			} else {
				directives[name] = strings.Trim(strings.TrimSpace(value), "\"")
			}
		}
	}
	return directives
}

func cdnCacheRequest(headers http.Header) (store, reuse bool) {
	directives := cdnCacheControl(headers)
	_, noStore := directives["no-store"]
	if noStore || headers.Get("Authorization") != "" || headers.Get("Cookie") != "" {
		return false, false
	}
	_, noCache := directives["no-cache"]
	_, maxAge := directives["max-age"]
	_, minFresh := directives["min-fresh"]
	revalidate := noCache || maxAge || minFresh || strings.EqualFold(headers.Get("Pragma"), "no-cache") ||
		headers.Get("If-None-Match") != "" || headers.Get("If-Modified-Since") != ""
	return true, !revalidate
}

func cdnFreshness(headers http.Header, now time.Time) (time.Duration, time.Duration) {
	directives := cdnCacheControl(headers)
	for _, blocked := range []string{"no-store", "no-cache", "private"} {
		if _, found := directives[blocked]; found {
			return 0, 0
		}
	}
	if headers.Get("Set-Cookie") != "" || strings.EqualFold(headers.Get("Pragma"), "no-cache") {
		return 0, 0
	}

	date, dateErr := http.ParseTime(headers.Get("Date"))
	if dateErr != nil {
		date = now
	}
	age := now.Sub(date)
	if value := headers.Get("Age"); value != "" {
		seconds, err := strconv.ParseInt(value, 10, 64)
		if err != nil || seconds < 0 || seconds >= int64(cdnMaximumLifetime/time.Second) {
			return 0, 0
		}
		age = max(age, time.Duration(seconds)*time.Second)
	}
	age = max(age, 0)

	for _, name := range []string{"s-maxage", "max-age"} {
		if value, found := directives[name]; found {
			seconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil || seconds <= 0 {
				return 0, 0
			}
			if limit := int64(cdnMaximumLifetime / time.Second); seconds > limit {
				seconds = limit
			}
			return time.Duration(seconds)*time.Second - age, age
		}
	}
	if expires := headers.Get("Expires"); expires != "" {
		if expiresAt, err := http.ParseTime(expires); err == nil {
			lifetime := expiresAt.Sub(date)
			if lifetime > cdnMaximumLifetime {
				lifetime = cdnMaximumLifetime
			}
			return lifetime - age, age
		}
		return 0, 0
	}
	return cdnDefaultLifetime - age, age
}

func newCachedCDNResponse(request, upstream, response http.Header, body []byte, now time.Time) cachedCDNResponse {
	lifetime, age := cdnFreshness(upstream, now)
	if lifetime <= 0 {
		return cachedCDNResponse{}
	}
	// Keep origins separate even when the upstream omits Vary: Origin.
	variant := http.Header{"Origin": slices.Clone(request.Values("Origin"))}
	for _, line := range upstream.Values("Vary") {
		for _, raw := range strings.Split(line, ",") {
			name := http.CanonicalHeaderKey(strings.TrimSpace(raw))
			if name == "" || name == "Accept-Encoding" {
				continue // Go's transport negotiates and decodes the same encoding for all clients.
			}
			if !slices.Contains(cdnRequestHeaders, name) {
				return cachedCDNResponse{}
			}
			variant[name] = slices.Clone(request.Values(name))
		}
	}
	return cachedCDNResponse{
		body: body, headers: response.Clone(), variant: variant,
		storedAt: now, expiresAt: now.Add(lifetime), age: age,
	}
}

func (r cachedCDNResponse) matches(request http.Header) bool {
	for k, values := range r.variant {
		if !slices.Equal(values, request.Values(k)) {
			return false
		}
	}
	return true
}

func (r cachedCDNResponse) responseHeaders(now time.Time) http.Header {
	headers := r.headers.Clone()
	headers.Set("Age", strconv.FormatInt(int64((r.age+now.Sub(r.storedAt))/time.Second), 10))
	return headers
}

func (h *CDNProxyHandler) cachedResponse(key string, request http.Header, now time.Time) (cachedCDNResponse, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	item, found := h.rewriteCache[key]
	return item, found && now.Before(item.expiresAt) && item.matches(request)
}

func (h *CDNProxyHandler) storeResponse(key string, request http.Header, item cachedCDNResponse) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if item.expiresAt.IsZero() {
		if existing, found := h.rewriteCache[key]; found && existing.matches(request) {
			delete(h.rewriteCache, key)
		}
		return
	}
	if _, found := h.rewriteCache[key]; !found && len(h.rewriteCache) >= cdnCacheEntries {
		for url, cached := range h.rewriteCache {
			if !item.storedAt.Before(cached.expiresAt) {
				delete(h.rewriteCache, url)
			}
		}
		if len(h.rewriteCache) >= cdnCacheEntries {
			return
		}
	}
	h.rewriteCache[key] = item
}
