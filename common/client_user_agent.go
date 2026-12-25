package common

import (
	"strings"

	"github.com/gin-gonic/gin"
)

const maxClientUserAgentBytes = 256

// ClientUserAgent is the User-Agent of the request, cut to a length that is
// safe to store with every log row.
func ClientUserAgent(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	userAgent := strings.TrimSpace(c.Request.UserAgent())
	if len(userAgent) <= maxClientUserAgentBytes {
		return userAgent
	}
	return strings.ToValidUTF8(userAgent[:maxClientUserAgentBytes], "")
}
