package bunny

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
)

// signDirectory signs a CDN URL with Bunny's advanced token authentication
// (HMAC-SHA256), with the token in the path so that every file under
// tokenPath (e.g. "/{videoId}/") is authorised by the same token. This is
// what HLS needs: the playlist's relative segment URLs inherit the token.
//
// Port of the directory case of Bunny's reference implementation
// (github.com/BunnyWay/BunnyCDN.TokenAuthentication, go/token.go, v2.1.0)
// without IP, country, referer or speed limits; the test checks it against
// output of the reference code.
func signDirectory(base, path, tokenPath, key string, expires int64) string {
	exp := strconv.FormatInt(expires, 10)
	// Signed parameters, sorted by name: only token_path here.
	signingData := "token_path=" + tokenPath
	urlData := "token_path=" + percentEncode(tokenPath)

	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(tokenPath)) // the signature path is token_path when set
	mac.Write([]byte(exp))
	mac.Write([]byte(signingData))
	token := "HS256-" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return base + "/bcdn_token=" + token + "&" + urlData + "&expires=" + exp + path
}

func percentEncode(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
