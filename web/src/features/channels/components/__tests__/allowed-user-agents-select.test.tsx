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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, test } from 'vitest'

import type { ClientUserAgent } from '../../types'
import { AllowedUserAgentsSelect } from '../allowed-user-agents-select'

function Fixture(props: {
  initial?: string[]
  customClients?: ClientUserAgent[]
  disabled?: boolean
}) {
  const [value, setValue] = useState(props.initial ?? [])
  return (
    <>
      <AllowedUserAgentsSelect
        value={value}
        onChange={setValue}
        customClients={props.customClients}
        disabled={props.disabled}
      />
      <output aria-label='Saved values'>{JSON.stringify(value)}</output>
    </>
  )
}

function savedValues() {
  return JSON.parse(screen.getByLabelText('Saved values').textContent ?? '')
}

describe('allowed User-Agents select', () => {
  test('picking a listed client saves its User-Agent value', async () => {
    const user = userEvent.setup()
    render(<Fixture />)

    await user.click(screen.getByRole('combobox'))
    await user.click(await screen.findByRole('option', { name: /Claude Code/ }))

    expect(savedValues()).toEqual(['claude-cli'])
  })

  test('picking Antigravity CLI saves the GenAI SDK User-Agent it sends', async () => {
    const user = userEvent.setup()
    render(<Fixture />)

    await user.click(screen.getByRole('combobox'))
    await user.click(
      await screen.findByRole('option', { name: /Antigravity CLI/ })
    )

    expect(savedValues()).toEqual(['google-genai-sdk'])
  })

  test('picking Antigravity saves the name its app User-Agent carries', async () => {
    const user = userEvent.setup()
    render(<Fixture />)

    await user.click(screen.getByRole('combobox'))
    await user.click(
      await screen.findByRole('option', { name: 'Antigravity (antigravity)' })
    )

    expect(savedValues()).toEqual(['antigravity'])
  })

  test('a client added in system settings can be picked and saves its value', async () => {
    const user = userEvent.setup()
    render(
      <Fixture customClients={[{ name: 'Team bot', value: 'team-bot/' }]} />
    )

    await user.click(screen.getByRole('combobox'))
    await user.click(
      await screen.findByRole('option', { name: 'Team bot (team-bot/)' })
    )

    expect(savedValues()).toEqual(['team-bot/'])
  })

  test('a typed custom client name is saved as its User-Agent value', async () => {
    const user = userEvent.setup()
    render(
      <Fixture customClients={[{ name: 'Team bot', value: 'team-bot/' }]} />
    )

    await user.type(screen.getByRole('combobox'), 'team bot,')

    expect(savedValues()).toEqual(['team-bot/'])
  })

  test('a custom client with a built-in value is listed once', async () => {
    const user = userEvent.setup()
    render(
      <Fixture customClients={[{ name: 'My Claude', value: 'Claude-CLI' }]} />
    )

    await user.type(screen.getByRole('combobox'), 'claude')

    const options = await screen.findAllByRole('option')
    expect(options.map((option) => option.textContent)).not.toContain(
      'My Claude (Claude-CLI)'
    )
    expect(options[0]).toHaveTextContent('Claude Code (claude-cli)')
  })

  test('searching by client name finds the client and offers adding last', async () => {
    const user = userEvent.setup()
    render(<Fixture />)

    await user.type(screen.getByRole('combobox'), 'claude c')

    const options = await screen.findAllByRole('option')
    expect(options).toHaveLength(2)
    expect(options[0]).toHaveTextContent('Claude Code (claude-cli)')
    expect(options[1]).toHaveTextContent('claude c')
  })

  test('a value outside the list can be added next to a saved one', async () => {
    const user = userEvent.setup()
    render(<Fixture initial={['claude-cli']} />)

    await user.type(screen.getByRole('combobox'), 'my-agent{Enter}')

    expect(savedValues()).toEqual(['claude-cli', 'my-agent'])
  })

  test('a typed client name is saved as its User-Agent value', async () => {
    const user = userEvent.setup()
    render(<Fixture />)

    await user.type(screen.getByRole('combobox'), 'claude code,')

    expect(savedValues()).toEqual(['claude-cli'])
  })

  test('a locked field cannot be edited', () => {
    render(<Fixture initial={['claude-cli']} disabled />)

    expect(screen.getByRole('combobox')).toBeDisabled()
  })
})
