package middleware

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const reqResLogPrefix = "[REQ-RES] "
const finalRequestErrorKey = "final_request_error"

// maxLoggedUserAgentBytes bounds the client-controlled User-Agent in a
// [REQ-RES] line.
const maxLoggedUserAgentBytes = 256

// RememberFinalRequestError stores the error reason that will be returned to the
// client for this request. Later calls overwrite earlier ones so only the
// final failure reason is kept for the merged [REQ-RES] line.
func RememberFinalRequestError(c *gin.Context, message string) {
	if c == nil || message == "" {
		return
	}
	c.Set(finalRequestErrorKey, message)
}

func appendReqResLog(line string, param gin.LogFormatterParams) string {
	tag, _ := param.Keys[RouteTagKey].(string)
	if tag != "relay" {
		return line
	}
	requestID, _ := param.Keys[common.RequestIdKey].(string)
	path := param.Path
	if strings.HasPrefix(path, "/api/oauth/") || strings.HasPrefix(path, "/oauth/") {
		path, _, _ = strings.Cut(path, "?")
	}
	userAgent := param.Request.UserAgent()
	if len(userAgent) > maxLoggedUserAgentBytes {
		userAgent = strings.ToValidUTF8(userAgent[:maxLoggedUserAgentBytes], "") + "..."
	}
	end := param.TimeStamp
	start := requestStartTime(requestID, end.Add(-param.Latency))
	record := map[string]any{
		"start_time": start.In(time.Local).Format(time.RFC3339),
		"end_time":   end.In(time.Local).Format(time.RFC3339),
		"node":       common.NodeName,
		"status":     strconv.Itoa(param.StatusCode),
		"method":     param.Method,
		"client_ip":  filterLabel(param.ClientIP),
		"user_agent": filterLabel(userAgent),
		"request_id": requestID,
		"path":       path,
		"latency":    param.Latency.String(),
		"user_id":    "-",
		"token_id":   "-",
		"token_name": "-",
		"channel_id": "-",
		"model_name": "-",
		"group":      "-",
		"is_stream":  "-",
	}
	if consume, ok := model.RequestConsumeLogFrom(param.Keys); ok {
		record["user_id"] = strconv.Itoa(consume.UserID)
		record["token_id"] = strconv.Itoa(consume.Params.TokenId)
		record["token_name"] = filterLabel(consume.Params.TokenName)
		record["channel_id"] = strconv.Itoa(consume.Params.ChannelId)
		record["model_name"] = filterLabel(consume.Params.ModelName)
		record["group"] = filterLabel(consume.Params.Group)
		record["is_stream"] = strconv.FormatBool(consume.Params.IsStream)
		record["prompt_tokens"] = consume.Params.PromptTokens
		record["completion_tokens"] = consume.Params.CompletionTokens
		record["quota"] = consume.Params.Quota
		record["content"] = consume.Params.Content
		record["use_time_seconds"] = consume.Params.UseTimeSeconds
		mergeConsumeOther(record, consume.Other)
	} else {
		fillReqResIdentityFromContext(record, param.Keys)
	}
	if msg, ok := param.Keys[finalRequestErrorKey].(string); ok && msg != "" {
		record["error"] = msg
	}
	encoded, err := common.Marshal(record)
	if err != nil {
		return line
	}
	return line + reqResLogPrefix + string(encoded) + "\n"
}

func fillReqResIdentityFromContext(record map[string]any, keys map[string]any) {
	if id, ok := contextInt(keys, "id"); ok && id > 0 {
		record["user_id"] = strconv.Itoa(id)
	}
	if tokenID, ok := contextInt(keys, "token_id"); ok && tokenID > 0 {
		record["token_id"] = strconv.Itoa(tokenID)
	}
	if name, ok := keys["token_name"].(string); ok && name != "" {
		record["token_name"] = name
	}
	if group, ok := keys[string(constant.ContextKeyUsingGroup)].(string); ok && group != "" {
		record["group"] = group
	} else if group, ok := keys["group"].(string); ok && group != "" {
		record["group"] = group
	}
	// A failed request has no consume log, so the model and channels come from
	// the request context. channel_id is the last channel tried; use_channel
	// lists every channel tried, in order.
	if modelName, ok := keys[string(constant.ContextKeyOriginalModel)].(string); ok && modelName != "" {
		record["model_name"] = modelName
	}
	if channelID, ok := contextInt(keys, string(constant.ContextKeyChannelId)); ok && channelID > 0 {
		record["channel_id"] = strconv.Itoa(channelID)
	}
	if name, ok := keys[string(constant.ContextKeyChannelName)].(string); ok && name != "" {
		record["channel_name"] = name
	}
	if channelType, ok := contextInt(keys, string(constant.ContextKeyChannelType)); ok && channelType > 0 {
		record["channel_type"] = channelType
	}
	if used, ok := keys["use_channel"].([]string); ok && len(used) > 0 {
		record["use_channel"] = used
	}
	if isStream, ok := keys[string(constant.ContextKeyIsStream)].(bool); ok {
		record["is_stream"] = strconv.FormatBool(isStream)
	}
}

func contextInt(keys map[string]any, key string) (int, bool) {
	value, ok := keys[key]
	if !ok || value == nil {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case string:
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func filterLabel(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func requestStartTime(requestID string, fallback time.Time) time.Time {
	if len(requestID) >= 14 {
		if parsed, err := time.ParseInLocation("20060102150405", requestID[:14], time.UTC); err == nil {
			return parsed
		}
	}
	return fallback
}

func mergeConsumeOther(record map[string]any, other map[string]any) {
	if len(other) == 0 {
		return
	}
	if admin, ok := other["admin_info"].(map[string]any); ok {
		for key, value := range admin {
			record[key] = value
		}
	}
	for key, value := range other {
		if key == "admin_info" {
			continue
		}
		record[key] = value
	}
}
