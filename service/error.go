package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: common.PublicErrorText(desc),
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(common.LogText("error: %s", text))
			text = "request to the upstream address failed"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, common.LogText("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, common.LogText("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

// MapUpstreamErrorForClient rewrites upstream/channel failure status codes for
// the API client only. Call after retry, auto-ban, and metrics have already used
// the original StatusCode. Local new-api client errors stay unchanged so 4xx
// remains reserved for customer-side failures.
func MapUpstreamErrorForClient(err *types.NewAPIError) {
	if err == nil {
		return
	}
	err.StatusCode = ClientStatusCode(err)
}

// ClientStatusCode is the status code MapUpstreamErrorForClient gives err.
func ClientStatusCode(err *types.NewAPIError) int {
	if err == nil {
		return 0
	}
	if !isUpstreamFacingError(err) {
		return err.StatusCode
	}
	return MapUpstreamErrorStatusForClient(err.StatusCode)
}

// MapUpstreamTaskErrorForClient applies the same client-facing status rewrite to
// task errors that originated from upstream/channel failures, and masks the
// upstream account identity in the message.
func MapUpstreamTaskErrorForClient(taskErr *taskdto.TaskError) {
	if taskErr == nil {
		return
	}
	taskErr.StatusCode = TaskClientStatusCode(taskErr)
	taskErr.Message = MaskUpstreamIdentity(taskErr.Message)
}

var (
	upstreamEmailPattern   = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	upstreamProductPattern = regexp.MustCompile(`(?i)magpie`)
)

// MaskUpstreamIdentity masks what an upstream error tells about the accounts
// behind a channel: email addresses and the name of the upstream account
// manager. Clients and the error logs their users see get the masked text;
// administrators keep the upstream text.
func MaskUpstreamIdentity(message string) string {
	message = upstreamEmailPattern.ReplaceAllString(message, "***")
	return upstreamProductPattern.ReplaceAllString(message, "***")
}

// ClientErrorMessage is the message a client receives for a failed request.
// An upstream 429 becomes the group saturation notice, since the upstream text
// describes the channel's own accounts; any other message has the upstream
// account identity masked.
func ClientErrorMessage(c *gin.Context, err *types.NewAPIError, upstreamURLs ...string) string {
	if err == nil {
		return ""
	}
	if err.StatusCode == http.StatusTooManyRequests && isUpstreamFacingError(err) {
		return i18n.T(c, i18n.MsgRelayGroupUpstreamSaturated)
	}
	return MaskUpstreamIdentity(err.MaskSensitiveError(upstreamURLs...))
}

// TaskClientStatusCode is the status code MapUpstreamTaskErrorForClient gives
// taskErr.
func TaskClientStatusCode(taskErr *taskdto.TaskError) int {
	if taskErr == nil {
		return 0
	}
	if taskErr.LocalError {
		return taskErr.StatusCode
	}
	return MapUpstreamErrorStatusForClient(taskErr.StatusCode)
}

// MapUpstreamErrorStatusForClient maps an upstream HTTP status to the status
// returned to API clients: timeouts to 504, auth/forbidden 401/403 to 502
// (channel credential failures must not look like the caller's own token),
// while 400/404/422/429 stay as-is so SDKs keep correct validation, not-found,
// and rate-limit handling. Other 4xx and unknown failures become 502; existing
// 5xx stay unchanged.
func MapUpstreamErrorStatusForClient(statusCode int) int {
	if statusCode >= 500 && statusCode <= 599 {
		return statusCode
	}
	switch statusCode {
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return http.StatusGatewayTimeout
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return statusCode
	case http.StatusUnauthorized, http.StatusForbidden:
		return http.StatusBadGateway
	default:
		if statusCode >= 400 && statusCode <= 499 {
			return http.StatusBadGateway
		}
		return http.StatusBadGateway
	}
}

func isUpstreamFacingError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if isLocalClientFacingError(err) {
		return false
	}
	if types.IsChannelError(err) {
		return true
	}
	switch err.GetErrorCode() {
	case types.ErrorCodeBadResponseStatusCode,
		types.ErrorCodeBadResponse,
		types.ErrorCodeBadResponseBody,
		types.ErrorCodeDoRequestFailed,
		types.ErrorCodeEmptyResponse,
		types.ErrorCodeReadResponseBodyFailed,
		types.ErrorCodeAwsInvokeError,
		types.ErrorCodeGetChannelFailed:
		return true
	}
	switch err.GetErrorType() {
	case types.ErrorTypeOpenAIError,
		types.ErrorTypeClaudeError,
		types.ErrorTypeUpstreamError,
		types.ErrorTypeGeminiError,
		types.ErrorTypeRerankError,
		types.ErrorTypeMidjourneyError:
		return true
	}
	return false
}

func isLocalClientFacingError(err *types.NewAPIError) bool {
	switch err.GetErrorCode() {
	case types.ErrorCodeInvalidRequest,
		types.ErrorCodeReadRequestBodyFailed,
		types.ErrorCodeInsufficientUserQuota,
		types.ErrorCodePreConsumeTokenQuotaFailed,
		types.ErrorCodeSensitiveWordsDetected,
		types.ErrorCodeDistillBlocked,
		types.ErrorCodeAccessDenied,
		types.ErrorCodeModelPriceError,
		types.ErrorCodeInvalidApiType,
		types.ErrorCodeCountTokenFailed,
		types.ErrorCodeConvertRequestFailed,
		types.ErrorCodeBadRequestBody,
		types.ErrorCodeModelNotFound,
		types.ErrorCodePromptBlocked,
		types.ErrorCodeViolationFeeGrokCSAM,
		types.ErrorCodeGenRelayInfoFailed,
		types.ErrorCodeJsonMarshalFailed:
		return true
	default:
		return false
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

// TaskErrorWrapper masks the upstream addresses of the task channel in network
// errors; see common.MaskSensitiveInfo.
func TaskErrorWrapper(err error, code string, statusCode int, upstreamURLs ...string) *taskdto.TaskError {
	text := common.PublicError(err).Error()
	lowerText := strings.ToLower(err.Error())
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(common.LogText("error: %s", common.MaskSensitiveInfo(err.Error(), upstreamURLs...)))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text, upstreamURLs...)
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &taskdto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    common.PublicError(apiErr.Err).Error(),
		StatusCode: apiErr.StatusCode,
		Error:      apiErr.Err,
	}
}
