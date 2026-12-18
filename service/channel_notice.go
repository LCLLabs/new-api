package service

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	// channelNoticeWindow is how long the first status change waits for others
	// to join its notice.
	channelNoticeWindow = 30 * time.Second
	// channelNoticeReasonMaxRunes keeps one long upstream error from crowding
	// the other channels out of a merged notice.
	channelNoticeReasonMaxRunes = 200
)

// channelStatusChange is one channel disabled or enabled automatically.
type channelStatusChange struct {
	channelId int
	name      string
	status    int
	reason    string
}

func (change channelStatusChange) text(lang string, reason string) (subject string, content string) {
	params := map[string]any{"Name": change.name, "Id": change.channelId, "Reason": reason}
	if change.status == common.ChannelStatusEnabled {
		return i18n.Translate(lang, i18n.MsgChannelNotifyEnabledSubject, params), i18n.Translate(lang, i18n.MsgChannelNotifyEnabledContent, params)
	}
	return i18n.Translate(lang, i18n.MsgChannelNotifyDisabledSubject, params), i18n.Translate(lang, i18n.MsgChannelNotifyDisabledContent, params)
}

var channelNotices struct {
	sync.Mutex
	pending []channelStatusChange
}

// queueChannelStatusNotice adds a status change to the next channel notice. The
// limit applies here, per channel and status, so that a merged notice is never
// dropped because of one flapping channel.
func queueChannelStatusNotice(change channelStatusChange) {
	notifyType := formatNotifyType(change.channelId, change.status)
	canSend, err := CheckNotificationLimit(0, notifyType)
	if err != nil {
		common.SysLog(common.LogText("failed to check notification limit: %s", err.Error()))
		return
	}
	if !canSend {
		common.SysLog(common.LogText("notification limit exceeded, skipping channel notice %s", notifyType))
		return
	}

	channelNotices.Lock()
	defer channelNotices.Unlock()
	channelNotices.pending = append(channelNotices.pending, change)
	if len(channelNotices.pending) == 1 {
		time.AfterFunc(channelNoticeWindow, func() { gopool.Go(FlushChannelNotices) })
	}
}

// FlushChannelNotices sends the waiting status changes now. A single change
// keeps its own notice; several share one, each on its own line with its own
// reason, in the order they happened.
func FlushChannelNotices() {
	channelNotices.Lock()
	changes := channelNotices.pending
	channelNotices.pending = nil
	channelNotices.Unlock()

	if len(changes) == 0 {
		return
	}
	if len(changes) == 1 {
		change := changes[0]
		notifyAdmins(formatNotifyType(change.channelId, change.status), false, receivesChannelNotices, func(lang string) (string, string) {
			return change.text(lang, change.reason)
		})
		return
	}
	notifyAdmins(dto.NotifyTypeChannelStatus, false, receivesChannelNotices, func(lang string) (string, string) {
		lines := make([]string, 0, len(changes))
		for i, change := range changes {
			reason := strings.Join(strings.Fields(change.reason), " ")
			if runes := []rune(reason); len(runes) > channelNoticeReasonMaxRunes {
				reason = string(runes[:channelNoticeReasonMaxRunes]) + "..."
			}
			_, content := change.text(lang, reason)
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, content))
		}
		return i18n.Translate(lang, i18n.MsgChannelNotifyBatchSubject, map[string]any{"Count": len(changes)}), strings.Join(lines, "\n")
	})
}
