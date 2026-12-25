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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

import type { UsageLog } from '../../data/schema'
import type { LogOtherData } from '../../types'
import { DetailsDialog } from '../dialogs/details-dialog'

const queryClients: QueryClient[] = []

function makeLog(other: LogOtherData): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 5,
    content: 'request rejected',
    username: 'user',
    token_name: 'token',
    model_name: 'gpt-test',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: 'channel',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

function renderDetails(
  isAdmin: boolean,
  other: LogOtherData = {
    admin_info: {
      reject_reason: 'blocked by channel policy',
    },
  }
): void {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(['status'], {}, { updatedAt: freshAt })
  queryClients.push(queryClient)

  render(
    <QueryClientProvider client={queryClient}>
      <DetailsDialog
        log={makeLog(other)}
        isAdmin={isAdmin}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    </QueryClientProvider>
  )
}

afterEach(() => {
  for (const queryClient of queryClients) {
    queryClient.clear()
  }
  queryClients.length = 0
})

describe('usage log reject reason', () => {
  test('shows the nested admin reject reason to admins', () => {
    renderDetails(true)

    expect(screen.getByText('Reject Reason')).toBeInTheDocument()
    expect(screen.getByText('blocked by channel policy')).toBeInTheDocument()
  })

  test('hides the nested admin reject reason from non-admin users', () => {
    renderDetails(false)

    expect(screen.queryByText('Reject Reason')).toBeNull()
    expect(screen.queryByText('blocked by channel policy')).toBeNull()
  })
})

describe('usage log upstream status code', () => {
  // An error log whose upstream 401 reached the client as 502.
  const remapped: LogOtherData = {
    admin_info: { upstream_status_code: 401 },
  }

  test('shows admins the upstream status code behind a rewritten one', () => {
    renderDetails(true, remapped)

    expect(screen.getByText('Upstream Status Code')).toBeInTheDocument()
    expect(screen.getByText('401')).toBeInTheDocument()
  })

  test('hides the upstream status code from the log owner', () => {
    renderDetails(false, remapped)

    expect(screen.queryByText('Upstream Status Code')).toBeNull()
    expect(screen.queryByText('401')).toBeNull()
  })
})

describe('usage log request client', () => {
  test('shows the log owner the user agent of the request', () => {
    renderDetails(false, { user_agent: 'claude-cli/2.1.0 (external, cli)' })

    expect(screen.getByText('User Agent')).toBeInTheDocument()
    expect(
      screen.getByText('claude-cli/2.1.0 (external, cli)')
    ).toBeInTheDocument()
  })

  test('omits the user agent row when the request had none', () => {
    renderDetails(false, {})

    expect(screen.queryByText('User Agent')).toBeNull()
  })
})
