package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
)

const webAPICacheKey = "__w3_web_api"
const webAPIRegistrationMarker = "__wx_api_load_error"

var webAPIBundleAttribute = regexp.MustCompile(`(?i)(\b(?:src|href)\s*=\s*["'])((?:https:)?//res\.wx\.qq\.com/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register(?:\.[a-z0-9_.-]+)?\.js(?:\?[^"'<>\s]*)?)(["'])`)

// versionWebAPIBundle synchronizes the HTML preload URL and the module import URL.
// A page-specific URL avoids reusing a native, unmodified module from Chromium's cache.
func versionWebAPIBundle(document string) (string, string, error) {
	if !webAPIBundleAttribute.MatchString(document) {
		return document, "", nil
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return document, "", err
	}
	imports := make(map[string]string)
	updated := webAPIBundleAttribute.ReplaceAllStringFunc(document, func(attribute string) string {
		parts := webAPIBundleAttribute.FindStringSubmatch(attribute)
		original := html.UnescapeString(parts[2])
		if strings.HasPrefix(original, "//") {
			original = "https:" + original
		}
		versioned, err := url.Parse(original)
		if err != nil {
			return attribute
		}
		query := versioned.Query()
		query.Set(webAPICacheKey, hex.EncodeToString(nonce[:]))
		versioned.RawQuery = query.Encode()
		imports[original] = versioned.String()
		return parts[1] + html.EscapeString(versioned.String()) + parts[3]
	})
	if len(imports) == 0 {
		return document, "", nil
	}
	mapJSON, err := json.Marshal(map[string]map[string]string{"imports": imports})
	if err != nil {
		return document, "", err
	}
	return updated, `<script type="importmap">` + string(mapJSON) + `</script>`, nil
}
