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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'

import { CLIENT_USER_AGENTS } from '../constants'
import type { ClientUserAgent } from '../types'

interface AllowedUserAgentsSelectProps {
  /** Supplied by FormControl to connect the label. */
  id?: string
  value: string[]
  onChange: (value: string[]) => void
  /** Clients the administrator added in system settings. */
  customClients?: ClientUserAgent[]
  disabled?: boolean
}

export function AllowedUserAgentsSelect(props: AllowedUserAgentsSelectProps) {
  const { t } = useTranslation()

  // Built-in clients come first; a custom client whose value is already
  // built in adds nothing.
  const clients = useMemo(() => {
    const builtIn: ClientUserAgent[] = CLIENT_USER_AGENTS.map((client) => ({
      name: client.name,
      value: client.value,
    }))
    const known = new Set(builtIn.map((client) => client.value.toLowerCase()))
    const custom = (props.customClients ?? []).filter(
      (client) => !known.has(client.value.toLowerCase())
    )
    return [...builtIn, ...custom]
  }, [props.customClients])

  const options = useMemo(
    () =>
      clients.map((client) => ({
        label: `${client.name} (${client.value})`,
        value: client.value,
      })),
    [clients]
  )

  // A typed client name such as "Claude Code" never appears in a User-Agent,
  // so saving it as is would block every request.
  const handleChange = (values: string[]) => {
    const userAgents = values.map(
      (value) =>
        clients.find(
          (client) => client.name.toLowerCase() === value.toLowerCase()
        )?.value ?? value
    )
    props.onChange([...new Set(userAgents)])
  }

  return (
    <MultiSelect
      id={props.id}
      options={options}
      selected={props.value}
      onChange={handleChange}
      placeholder={t('Select clients or add a custom User-Agent')}
      allowCreate
      disabled={props.disabled}
    />
  )
}
