/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { describe, expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

function openaiForm(allowedUserAgents: string[]) {
  return channelFormSchema.parse({
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Claude Code only',
    type: 1,
    key: 'sk-test',
    models: 'claude-sonnet-4-5',
    allowed_user_agents: allowedUserAgents,
  })
}

function settingOf(payload: { setting?: string | null }) {
  return JSON.parse(payload.setting ?? '{}') as Record<string, unknown>
}

describe('channel allowed User-Agents', () => {
  test('saving a list stores the trimmed, non-blank entries in the channel setting', () => {
    const setting = settingOf(
      transformFormDataToCreatePayload(
        openaiForm([' claude-cli ', '', 'codex_cli_rs'])
      ).channel
    )

    expect(setting.allowed_user_agents).toEqual(['claude-cli', 'codex_cli_rs'])
  })

  test('saving an empty list omits the field so the channel accepts every client', () => {
    const setting = settingOf(
      transformFormDataToCreatePayload(openaiForm([])).channel
    )

    expect(setting).not.toHaveProperty('allowed_user_agents')
  })

  test('editing a channel loads its saved list and keeps it on save', () => {
    const channel = channelSchema.parse({
      id: 9,
      name: 'Claude Code only',
      type: 1,
      key: '',
      status: 1,
      created_time: 1,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      models: 'claude-sonnet-4-5',
      group: 'default',
      setting: '{"allowed_user_agents":["claude-cli"]}',
    })

    const form = transformChannelToFormDefaults(channel)

    expect(form.allowed_user_agents).toEqual(['claude-cli'])
    expect(
      settingOf(transformFormDataToUpdatePayload(form, 9)).allowed_user_agents
    ).toEqual(['claude-cli'])
  })
})
