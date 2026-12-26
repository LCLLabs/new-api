package operation_setting

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// ClientUserAgentsOptionKey is the option holding the administrator's own
// clients offered for a channel's allowed User-Agents.
const ClientUserAgentsOptionKey = "client_user_agent_setting.clients"

const (
	maxClientUserAgents      = 100
	maxClientUserAgentLength = 256
)

// ClientUserAgent is a client offered for a channel's allowed User-Agents.
// Value is the substring its requests carry in their User-Agent; a channel
// keeps a copy of the value, so editing the list leaves saved channels as they
// are.
type ClientUserAgent struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ClientUserAgentSetting struct {
	Clients []ClientUserAgent `json:"clients"`
}

var clientUserAgentSetting = ClientUserAgentSetting{Clients: []ClientUserAgent{}}

func init() {
	config.GlobalConfig.Register("client_user_agent_setting", &clientUserAgentSetting)
}

// GetClientUserAgents returns a copy of the administrator's clients.
func GetClientUserAgents() []ClientUserAgent {
	clients := slices.Clone(clientUserAgentSetting.Clients)
	if clients == nil {
		return []ClientUserAgent{}
	}
	return clients
}

// ValidateClientUserAgents checks the JSON list saved as
// ClientUserAgentsOptionKey: every client has a name and a value, and no value
// appears twice.
func ValidateClientUserAgents(value string) error {
	var clients []ClientUserAgent
	if err := common.UnmarshalJsonStr(value, &clients); err != nil {
		return common.NewMessage("Invalid client User-Agent list: {{error}}", map[string]any{"error": err.Error()})
	}
	if len(clients) > maxClientUserAgents {
		return common.NewMessage("At most {{count}} client User-Agents can be saved", map[string]any{"count": maxClientUserAgents})
	}
	seen := make(map[string]bool, len(clients))
	for _, client := range clients {
		name := strings.TrimSpace(client.Name)
		userAgent := strings.ToLower(strings.TrimSpace(client.Value))
		if name == "" || userAgent == "" {
			return common.NewMessage("Each client needs a name and a User-Agent value")
		}
		if len(name) > maxClientUserAgentLength || len(userAgent) > maxClientUserAgentLength {
			return common.NewMessage("A client name or User-Agent value is longer than {{count}} characters", map[string]any{"count": maxClientUserAgentLength})
		}
		if seen[userAgent] {
			return common.NewMessage("The User-Agent value {{value}} is listed more than once", map[string]any{"value": strings.TrimSpace(client.Value)})
		}
		seen[userAgent] = true
	}
	return nil
}
