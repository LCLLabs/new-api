package operation_setting

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateClientUserAgents(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "empty list", value: `[]`},
		{name: "named clients", value: `[{"name":"Antigravity","value":"antigravity/"},{"name":"My agent","value":"my-agent"}]`},
		{name: "not a list", value: `{"name":"x"}`, wantErr: true},
		{name: "missing name", value: `[{"name":" ","value":"my-agent"}]`, wantErr: true},
		{name: "missing value", value: `[{"name":"My agent","value":""}]`, wantErr: true},
		{name: "value repeated ignoring case and spaces", value: `[{"name":"A","value":"my-agent"},{"name":"B","value":" My-Agent "}]`, wantErr: true},
		{name: "value too long", value: `[{"name":"A","value":"` + strings.Repeat("a", 257) + `"}]`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateClientUserAgents(tt.value)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestSavedClientUserAgentsAreListed(t *testing.T) {
	saved := clientUserAgentSetting
	t.Cleanup(func() { clientUserAgentSetting = saved })

	cfg := config.GlobalConfig.Get("client_user_agent_setting")
	require.NotNil(t, cfg)
	require.NoError(t, config.UpdateConfigFromMap(cfg, map[string]string{
		"clients": `[{"name":"Antigravity","value":"antigravity/"}]`,
	}))

	assert.Equal(t, []ClientUserAgent{{Name: "Antigravity", Value: "antigravity/"}}, GetClientUserAgents())
}
