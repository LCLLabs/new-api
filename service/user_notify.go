package service

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// receivesChannelNotices reports whether an administrator receives channel
// notices. Until they choose, the root user does and the others do not.
func receivesChannelNotices(role int, setting dto.UserSetting) bool {
	if setting.ChannelNotifyEnabled != nil {
		return *setting.ChannelNotifyEnabled
	}
	return role == common.RoleRootUser
}

// NotifyChannelWatchers sends a channel notice at once to every administrator
// who receives them. Automatic status changes go through
// queueChannelStatusNotice instead, which merges them. render builds the
// subject and content in the recipient's saved language; an empty language
// means DEFAULT_LANGUAGE.
func NotifyChannelWatchers(notifyType string, render func(lang string) (subject string, content string)) {
	notifyAdmins(notifyType, true, receivesChannelNotices, render)
}

// NotifyUpstreamModelUpdateWatchers sends the upstream model update notice to
// every administrator who enabled it. render builds the subject and content in
// the recipient's saved language; an empty language means DEFAULT_LANGUAGE.
func NotifyUpstreamModelUpdateWatchers(render func(lang string) (subject string, content string)) {
	sentCount := notifyAdmins(dto.NotifyTypeChannelUpdate, true, func(_ int, setting dto.UserSetting) bool {
		return setting.UpstreamModelUpdateNotifyEnabled
	}, render)
	common.SysLog(common.LogText("upstream model update notifications sent: %d", sentCount))
}

// notifyAdmins sends a notice to each enabled administrator for whom receives
// returns true, and returns how many notices it sent. limited applies the
// per-user notification limit; callers that limit beforehand turn it off.
func notifyAdmins(notifyType string, limited bool, receives func(role int, setting dto.UserSetting) bool, render func(lang string) (subject string, content string)) int {
	var users []model.User
	if err := model.DB.
		Select("id", "email", "role", "status", "setting").
		Where("status = ? AND role >= ?", common.UserStatusEnabled, common.RoleAdminUser).
		Find(&users).Error; err != nil {
		common.SysLog(common.LogText("failed to query administrators to notify: %s", err.Error()))
		return 0
	}

	sentCount := 0
	for _, user := range users {
		userSetting := user.GetSetting()
		if !receives(user.Role, userSetting) {
			continue
		}
		subject, content := render(userSetting.Language)
		send := sendNotify
		if limited {
			send = NotifyUser
		}
		err := send(user.Id, user.Email, userSetting, notifyType, func(string) dto.Notify {
			return dto.NewNotify(notifyType, subject, content, nil)
		})
		if err != nil {
			common.SysLog(common.LogText("failed to send notice %s to user %d: %s", notifyType, user.Id, err.Error()))
			continue
		}
		sentCount++
	}
	return sentCount
}

var errNotificationLimitExceeded = errors.New("notification limit exceeded")

// NotifyUser sends one notice as sendNotify does, within the user's limit for
// its type. It counts once however many methods it uses.
func NotifyUser(userId int, userEmail string, userSetting dto.UserSetting, notifyType string, render func(method string) dto.Notify) error {
	// Check notification limit
	canSend, err := CheckNotificationLimit(userId, notifyType)
	if err != nil {
		common.SysLog(common.LogText("failed to check notification limit: %s", err.Error()))
		return err
	}
	if !canSend {
		return fmt.Errorf("%w for user %d with type %s", errNotificationLimitExceeded, userId, notifyType)
	}
	return sendNotify(userId, userEmail, userSetting, notifyType, render)
}

// sendNotify sends one notice through every method the user selected. render
// builds the notice for a method, since some take HTML and others plain text.
// A method that fails does not stop the others; their errors are joined.
func sendNotify(userId int, userEmail string, userSetting dto.UserSetting, _ string, render func(method string) dto.Notify) error {
	var errs []error
	for _, method := range userSetting.NotifyMethods() {
		if err := sendNotifyByMethod(method, userId, userEmail, userSetting, render(method)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", method, err))
		}
	}
	return errors.Join(errs...)
}

func sendNotifyByMethod(method string, userId int, userEmail string, userSetting dto.UserSetting, data dto.Notify) error {
	switch method {
	case dto.NotifyTypeEmail:
		// 优先使用设置中的通知邮箱，如果为空则使用用户的默认邮箱
		emailToUse := userSetting.NotificationEmail
		if emailToUse == "" {
			emailToUse = userEmail
		}
		if emailToUse == "" {
			common.SysLog(common.LogText("user %d has no email, skip sending email", userId))
			return nil
		}
		return sendEmailNotify(emailToUse, data)
	case dto.NotifyTypeWebhook:
		webhookURLStr := userSetting.WebhookUrl
		if webhookURLStr == "" {
			common.SysLog(common.LogText("user %d has no webhook url, skip sending webhook", userId))
			return nil
		}

		// 获取 webhook secret
		webhookSecret := userSetting.WebhookSecret
		return SendWebhookNotify(webhookURLStr, webhookSecret, data)
	case dto.NotifyTypeBark:
		barkURL := userSetting.BarkUrl
		if barkURL == "" {
			common.SysLog(common.LogText("user %d has no bark url, skip sending bark", userId))
			return nil
		}
		return sendBarkNotify(barkURL, data)
	case dto.NotifyTypeGotify:
		gotifyUrl := userSetting.GotifyUrl
		gotifyToken := userSetting.GotifyToken
		if gotifyUrl == "" || gotifyToken == "" {
			common.SysLog(common.LogText("user %d has no gotify url or token, skip sending gotify", userId))
			return nil
		}
		return sendGotifyNotify(gotifyUrl, gotifyToken, userSetting.GotifyPriority, data)
	case dto.NotifyTypeWeCom:
		if userSetting.WeComWebhookUrl == "" {
			common.SysLog(common.LogText("user %d has no wecom webhook url, skip sending wecom", userId))
			return nil
		}
		return sendWeComNotify(userSetting.WeComWebhookUrl, data)
	}
	return nil
}

const (
	// weComTextMaxBytes is the longest text message a WeCom group robot accepts.
	weComTextMaxBytes = 2048
	// weComMaxMessages bounds how many messages one notice takes, since a robot
	// accepts only 20 a minute.
	weComMaxMessages = 5
)

// sendWeComNotify sends a notice to a WeCom group robot, as several messages
// when it is too long for one. They break between lines where possible.
func sendWeComNotify(webhookURL string, data dto.Notify) error {
	text := data.Content
	for _, value := range data.Values {
		text = strings.Replace(text, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}
	// Most notices already open with their title.
	if !strings.HasPrefix(text, data.Title) {
		text = data.Title + "\n" + text
	}
	text = strings.ToValidUTF8(text, "")
	for sent := 1; len(text) > weComTextMaxBytes; sent++ {
		if sent == weComMaxMessages {
			const ellipsis = "..."
			text = strings.ToValidUTF8(text[:weComTextMaxBytes-len(ellipsis)], "") + ellipsis
			break
		}
		cut := strings.LastIndexByte(text[:weComTextMaxBytes+1], '\n')
		if cut < weComTextMaxBytes/2 {
			cut = len(strings.ToValidUTF8(text[:weComTextMaxBytes], ""))
		}
		if err := postWeComText(webhookURL, text[:cut]); err != nil {
			return err
		}
		text = strings.TrimPrefix(text[cut:], "\n")
	}
	return postWeComText(webhookURL, text)
}

func postWeComText(webhookURL string, text string) error {
	payloadBytes, err := common.Marshal(map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": text},
	})
	if err != nil {
		return fmt.Errorf("failed to marshal wecom payload: %v", err)
	}

	var resp *http.Response
	if system_setting.EnableWorker() {
		resp, err = DoWorkerRequest(&WorkerRequest{
			URL:     webhookURL,
			Key:     system_setting.WorkerValidKey,
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    payloadBytes,
		})
	} else {
		// SSRF防护：验证企业微信机器人URL（非Worker模式）
		if err := ValidateSSRFProtectedFetchURL(webhookURL); err != nil {
			return fmt.Errorf("request reject: %v", err)
		}
		resp, err = GetSSRFProtectedHTTPClient().Post(webhookURL, "application/json", bytes.NewReader(payloadBytes))
	}
	if err != nil {
		// The robot key is in the URL, which url.Error would put in the log.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("failed to send wecom request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("wecom request failed with status code: %d", resp.StatusCode)
	}
	// A rejected message still answers HTTP 200; errcode tells the outcome.
	var result struct {
		ErrCode *int   `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := common.DecodeJson(io.LimitReader(resp.Body, 64<<10), &result); err != nil {
		return fmt.Errorf("failed to decode wecom response: %v", err)
	}
	if result.ErrCode == nil {
		return errors.New("wecom response has no errcode")
	}
	if *result.ErrCode != 0 {
		return fmt.Errorf("wecom rejected the message: errcode=%d errmsg=%s", *result.ErrCode, result.ErrMsg)
	}
	return nil
}

func sendEmailNotify(userEmail string, data dto.Notify) error {
	return common.SendEmail(data.Title, userEmail, notifyEmailHTML(data))
}

// notifyEmailHTML renders a notice as the HTML body of a mail. Only the
// low-balance notice is written as HTML; the others are plain text that can
// quote upstream errors.
func notifyEmailHTML(data dto.Notify) string {
	content := data.Content
	// 处理占位符
	for _, value := range data.Values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}
	if data.Type != dto.NotifyTypeQuotaExceed {
		content = strings.ReplaceAll(html.EscapeString(content), "\n", "<br/>")
	}
	return content
}

func sendBarkNotify(barkURL string, data dto.Notify) error {
	// 处理占位符
	content := data.Content
	for _, value := range data.Values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}

	// 替换模板变量
	finalURL := strings.ReplaceAll(barkURL, "{{title}}", url.QueryEscape(data.Title))
	finalURL = strings.ReplaceAll(finalURL, "{{content}}", url.QueryEscape(content))

	// 发送GET请求到Bark
	var req *http.Request
	var resp *http.Response
	var err error

	if system_setting.EnableWorker() {
		// 使用worker发送请求
		workerReq := &WorkerRequest{
			URL:    finalURL,
			Key:    system_setting.WorkerValidKey,
			Method: http.MethodGet,
			Headers: map[string]string{
				"User-Agent": "OneAPI-Bark-Notify/1.0",
			},
		}

		resp, err = DoWorkerRequest(workerReq)
		if err != nil {
			return fmt.Errorf("failed to send bark request through worker: %v", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("bark request failed with status code: %d", resp.StatusCode)
		}
	} else {
		// SSRF防护：验证Bark URL（非Worker模式）
		if err := ValidateSSRFProtectedFetchURL(finalURL); err != nil {
			return fmt.Errorf("request reject: %v", err)
		}

		// 直接发送请求
		req, err = http.NewRequest(http.MethodGet, finalURL, nil)
		if err != nil {
			return fmt.Errorf("failed to create bark request: %v", err)
		}

		// 设置User-Agent
		req.Header.Set("User-Agent", "OneAPI-Bark-Notify/1.0")

		// 发送请求
		client := GetSSRFProtectedHTTPClient()
		resp, err = client.Do(req)
		if err != nil {
			return fmt.Errorf("failed to send bark request: %v", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("bark request failed with status code: %d", resp.StatusCode)
		}
	}

	return nil
}

func sendGotifyNotify(gotifyUrl string, gotifyToken string, priority int, data dto.Notify) error {
	// 处理占位符
	content := data.Content
	for _, value := range data.Values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}

	// 构建完整的 Gotify API URL
	// 确保 URL 以 /message 结尾
	finalURL := strings.TrimSuffix(gotifyUrl, "/") + "/message?token=" + url.QueryEscape(gotifyToken)

	// Gotify优先级范围0-10，如果超出范围则使用默认值5
	if priority < 0 || priority > 10 {
		priority = 5
	}

	// 构建 JSON payload
	type GotifyMessage struct {
		Title    string `json:"title"`
		Message  string `json:"message"`
		Priority int    `json:"priority"`
	}

	payload := GotifyMessage{
		Title:    data.Title,
		Message:  content,
		Priority: priority,
	}

	// 序列化为 JSON
	payloadBytes, err := common.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal gotify payload: %v", err)
	}

	var req *http.Request
	var resp *http.Response

	if system_setting.EnableWorker() {
		// 使用worker发送请求
		workerReq := &WorkerRequest{
			URL:    finalURL,
			Key:    system_setting.WorkerValidKey,
			Method: http.MethodPost,
			Headers: map[string]string{
				"Content-Type": "application/json; charset=utf-8",
				"User-Agent":   "OneAPI-Gotify-Notify/1.0",
			},
			Body: payloadBytes,
		}

		resp, err = DoWorkerRequest(workerReq)
		if err != nil {
			return fmt.Errorf("failed to send gotify request through worker: %v", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("gotify request failed with status code: %d", resp.StatusCode)
		}
	} else {
		// SSRF防护：验证Gotify URL（非Worker模式）
		if err := ValidateSSRFProtectedFetchURL(finalURL); err != nil {
			return fmt.Errorf("request reject: %v", err)
		}

		// 直接发送请求
		req, err = http.NewRequest(http.MethodPost, finalURL, bytes.NewBuffer(payloadBytes))
		if err != nil {
			return fmt.Errorf("failed to create gotify request: %v", err)
		}

		// 设置请求头
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("User-Agent", "NewAPI-Gotify-Notify/1.0")

		// 发送请求
		client := GetSSRFProtectedHTTPClient()
		resp, err = client.Do(req)
		if err != nil {
			return fmt.Errorf("failed to send gotify request: %v", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("gotify request failed with status code: %d", resp.StatusCode)
		}
	}

	return nil
}
