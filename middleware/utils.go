package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	RememberFinalRequestError(c, common.LocalLogPreview(message))
	_, preparedPluginRoute := c.Get(pluginruntime.ContextKeyRouteRequest)
	if !preparedPluginRoute || !RespondTaskPluginError(c, &dto.TaskError{
		Code:       codeStr,
		Message:    message,
		StatusCode: statusCode,
	}) {
		c.JSON(statusCode, gin.H{
			"error": gin.H{
				"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
				"type":    "new_api_error",
				"code":    codeStr,
			},
		})
	}
	c.Abort()
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", userId, message))
}

// abortWithOpenAiMessageKey responds in the request language and overwrites
// [REQ-RES].error with the English text afterward.
func abortWithOpenAiMessageKey(c *gin.Context, statusCode int, key string, params map[string]any, code ...types.ErrorCode) {
	var args []map[string]any
	if params != nil {
		args = []map[string]any{params}
	}
	abortWithOpenAiMessage(c, statusCode, i18n.T(c, key, args...), code...)
	RememberFinalRequestError(c, common.LocalLogPreview(i18n.Translate("en", key, args...)))
}

// abortTokenAuthMessage aborts a TokenAuth 401/403 failure first, then lets a
// uniquely owned native task route with meta.earlyNativeError customize only
// the JSON response body while keeping the host's HTTP status.
func abortTokenAuthMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = string(code[0])
	}
	userId := c.GetInt("id")
	RememberFinalRequestError(c, common.LocalLogPreview(message))
	c.Abort()
	if !respondEarlyNativeAuthError(c, statusCode) {
		c.JSON(statusCode, gin.H{
			"error": gin.H{
				"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
				"type":    "new_api_error",
				"code":    codeStr,
			},
		})
	}
	logger.LogError(c.Request.Context(), common.LogText("user %d | %s", userId, message))
}

// abortTokenAuthMessageKey is abortTokenAuthMessage in the request language,
// and overwrites [REQ-RES].error with the English text afterward.
func abortTokenAuthMessageKey(c *gin.Context, statusCode int, key string, params map[string]any, code ...types.ErrorCode) {
	var args []map[string]any
	if params != nil {
		args = []map[string]any{params}
	}
	abortTokenAuthMessage(c, statusCode, i18n.T(c, key, args...), code...)
	RememberFinalRequestError(c, common.LocalLogPreview(i18n.Translate("en", key, args...)))
}

// invalidRequestStatus is the status of a request whose body could not be
// read or parsed: 413 when the body exceeds MAX_REQUEST_BODY_MB, else 400.
func invalidRequestStatus(err error) int {
	if common.IsRequestBodyTooLargeError(err) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	RememberFinalRequestError(c, common.LocalLogPreview(description))
	c.JSON(statusCode, gin.H{
		"description": common.PublicErrorText(description),
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
