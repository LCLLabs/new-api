package middleware

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayRequestWritesReqResLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	previousNode := common.NodeName
	var output bytes.Buffer
	gin.DefaultWriter = &output
	common.NodeName = "n1-10.10.10.198"
	t.Cleanup(func() {
		gin.DefaultWriter = previousWriter
		common.NodeName = previousNode
	})

	other := model.NewLogOther()
	require.True(t, other.SetPublic("request_path", "/v1/chat/completions"))
	require.True(t, other.SetPublic("billing_source", "wallet"))
	require.True(t, other.SetAdmin("use_channel", []string{"3"}))

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/chat/completions", RouteTag("relay"), func(c *gin.Context) {
		c.Set(common.RequestIdKey, "202610221226525022079228268d9d6zJYy1KOF")
		model.RememberRequestConsumeLog(c, 2, model.RecordConsumeLogParams{
			ChannelId:        3,
			PromptTokens:     17,
			CompletionTokens: 1001,
			ModelName:        "glm-5.3-flash",
			TokenName:        "xusenqi-default",
			Quota:            193,
			TokenId:          6,
			UseTimeSeconds:   16,
			IsStream:         false,
			Group:            "default",
			Other:            other,
		})
		c.Status(http.StatusOK)
	})

	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	request.RemoteAddr = "117.50.190.4:1234"
	request.Header.Set("User-Agent", "claude-cli/2.0.14 (external, cli)")
	router.ServeHTTP(httptest.NewRecorder(), request)

	body := output.String()
	assert.Contains(t, body, "[GIN]")
	line, ok := reqResLine(body)
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, time.Date(2026, 10, 22, 12, 26, 52, 0, time.UTC).In(time.Local).Format(time.RFC3339), record["start_time"])
	assert.Equal(t, "n1-10.10.10.198", record["node"])
	assert.Equal(t, "200", record["status"])
	assert.Equal(t, "POST", record["method"])
	assert.Equal(t, "117.50.190.4", record["client_ip"])
	assert.Equal(t, "claude-cli/2.0.14 (external, cli)", record["user_agent"])
	assert.Equal(t, "2", record["user_id"])
	assert.Equal(t, "3", record["channel_id"])
	assert.Equal(t, "glm-5.3-flash", record["model_name"])
	assert.Equal(t, "6", record["token_id"])
	assert.Equal(t, "xusenqi-default", record["token_name"])
	assert.Equal(t, "default", record["group"])
	assert.Equal(t, "false", record["is_stream"])
	assert.Equal(t, "/v1/chat/completions", record["path"])
	assert.Equal(t, float64(17), record["prompt_tokens"])
	assert.Equal(t, float64(193), record["quota"])
	assert.Equal(t, "wallet", record["billing_source"])
	assert.Equal(t, []any{"3"}, record["use_channel"])
	assert.NotContains(t, record, "admin_info")
}

func TestNonRelayRequestOmitsReqResLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.GET("/api/status", RouteTag("api"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/status", nil))

	assert.NotContains(t, output.String(), "[REQ-RES]")
}

func TestRelayWithoutConsumeLogStillWritesAccessFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/chat/completions", RouteTag("relay"), func(c *gin.Context) {
		c.Status(http.StatusUnauthorized)
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))

	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, "401", record["status"])
	assert.Equal(t, "-", record["user_id"])
	assert.Equal(t, "-", record["model_name"])
	assert.NotContains(t, record, "quota")
	assert.NotContains(t, record, "error")
}

func TestRelayFinalRequestErrorAppearsInReqResLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/chat/completions", RouteTag("relay"), func(c *gin.Context) {
		c.Set(common.RequestIdKey, "202610221226525022079228268d9d6zJYy1KOF")
		RememberFinalRequestError(c, "channel error (channel #3, status code: 503): upstream unavailable")
		RememberFinalRequestError(c, "relay error: no available channel for model glm-5.3-flash")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "relay error: no available channel for model glm-5.3-flash"}})
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))

	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, "503", record["status"])
	assert.Equal(t, "relay error: no available channel for model glm-5.3-flash", record["error"])
}

func TestRelayAuthAbortErrorAppearsInReqResLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/messages", RouteTag("relay"), func(c *gin.Context) {
		c.Set(common.RequestIdKey, "202610280401457651619368268d9d6pVE2ebOI")
		abortWithOpenAiMessage(c, http.StatusUnauthorized, "Invalid token")
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/messages", nil))

	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, "401", record["status"])
	assert.Equal(t, "Invalid token", record["error"])
}

func TestRelayReqResLogKeepsEnglishWhenResponseIsTranslated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/messages", RouteTag("relay"), func(c *gin.Context) {
		abortWithOpenAiMessageKey(c, http.StatusUnauthorized, i18n.MsgTokenExpired, nil)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req.Header.Set("Accept-Language", "zh-CN")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	assert.Contains(t, recorder.Body.String(), "令牌已过期")
	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, "Token expired", record["error"])
}

// TokenAuth failures go through abortTokenAuthMessageKey: the client gets
// the request language, [REQ-RES] keeps the English text.
func TestTokenAuthAbortKeepsEnglishInReqResLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/messages", RouteTag("relay"), func(c *gin.Context) {
		abortTokenAuthMessageKey(c, http.StatusForbidden, i18n.MsgAuthTokenGroupForbidden, map[string]any{"Group": "vip"})
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req.Header.Set("Accept-Language", "zh-CN")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Contains(t, recorder.Body.String(), i18n.Translate("zh-CN", i18n.MsgAuthTokenGroupForbidden, map[string]any{"Group": "vip"}))
	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, "403", record["status"])
	assert.Equal(t, i18n.Translate("en", i18n.MsgAuthTokenGroupForbidden, map[string]any{"Group": "vip"}), record["error"])
	assert.NotEqual(t, record["error"], i18n.Translate("zh-CN", i18n.MsgAuthTokenGroupForbidden, map[string]any{"Group": "vip"}))
}

func TestRelayReqResLogFillsIdentityFromContextWithoutConsumeLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/messages", RouteTag("relay"), func(c *gin.Context) {
		c.Set("id", 42)
		c.Set("token_id", 7)
		c.Set("token_name", "expired-token")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		abortWithOpenAiMessageKey(c, http.StatusUnauthorized, i18n.MsgTokenExpired, nil)
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/messages", nil))

	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))
	assert.Equal(t, "401", record["status"])
	assert.Equal(t, "Token expired", record["error"])
	assert.Equal(t, "42", record["user_id"])
	assert.Equal(t, "7", record["token_id"])
	assert.Equal(t, "expired-token", record["token_name"])
	assert.Equal(t, "default", record["group"])
}

func TestRelayReqResLogNamesModelAndChannelsOfFailedRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	var output bytes.Buffer
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	router := gin.New()
	SetUpLogger(router)
	router.POST("/v1/messages", RouteTag("relay"), func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-fable-5-2")
		common.SetContextKey(c, constant.ContextKeyIsStream, true)
		for _, channel := range []struct {
			id   int
			name string
		}{{11, "claude-org-a"}, {15, "claude-org-b"}} {
			common.SetContextKey(c, constant.ContextKeyChannelId, channel.id)
			common.SetContextKey(c, constant.ContextKeyChannelName, channel.name)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAnthropic)
			c.Set("use_channel", append(c.GetStringSlice("use_channel"), strconv.Itoa(channel.id)))
		}
		RememberFinalRequestError(c, "rate limit exceeded")
		c.Status(http.StatusTooManyRequests)
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/messages", nil))

	line, ok := reqResLine(output.String())
	require.True(t, ok)
	var record map[string]any
	require.NoError(t, common.UnmarshalJsonStr(line, &record))
	assert.Equal(t, "429", record["status"])
	assert.Equal(t, "rate limit exceeded", record["error"])
	assert.Equal(t, "claude-fable-5-2", record["model_name"])
	assert.Equal(t, "15", record["channel_id"], "channel_id is the last channel tried")
	assert.Equal(t, "claude-org-b", record["channel_name"])
	assert.EqualValues(t, constant.ChannelTypeAnthropic, record["channel_type"])
	assert.Equal(t, []any{"11", "15"}, record["use_channel"])
	assert.Equal(t, "true", record["is_stream"])
}

func TestRelayReqResLogRecordsUserAgentOfRejectedRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWriter := gin.DefaultWriter
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })

	for _, tc := range []struct{ name, userAgent, logged string }{
		{"short value is kept", "curl/8.5.0", "curl/8.5.0"},
		{"missing value is a dash", "", "-"},
		{"long value is cut on a character boundary", strings.Repeat("a", 255) + "中文", strings.Repeat("a", 255) + "..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			gin.DefaultWriter = &output
			router := gin.New()
			SetUpLogger(router)
			router.POST("/v1/messages", RouteTag("relay"), func(c *gin.Context) {
				c.Status(http.StatusServiceUnavailable)
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			request.Header.Set("User-Agent", tc.userAgent)
			router.ServeHTTP(httptest.NewRecorder(), request)

			line, ok := reqResLine(output.String())
			require.True(t, ok)
			var record map[string]any
			require.NoError(t, common.UnmarshalJsonStr(line, &record))
			assert.Equal(t, tc.logged, record["user_agent"])
		})
	}
}

func reqResLine(output string) (string, bool) {
	for line := range strings.SplitSeq(output, "\n") {
		payload, ok := strings.CutPrefix(line, "[REQ-RES] ")
		if ok {
			return payload, true
		}
	}
	return "", false
}
