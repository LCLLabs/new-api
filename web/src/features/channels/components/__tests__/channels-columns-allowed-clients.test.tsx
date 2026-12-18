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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import { expect, test } from 'vitest'

import { channelSchema, type Channel } from '../../types'
import { useChannelsColumns } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

function NameCell(props: { channel: Channel }) {
  const table = useReactTable({
    data: [props.channel],
    columns: useChannelsColumns({ enableSelection: false }),
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0]?.getAllCells()
    .find((item) => item.column.id === 'name')

  return cell ? flexRender(cell.column.columnDef.cell, cell.getContext()) : null
}

function renderNameCell(setting: string) {
  const channel = channelSchema.parse({
    id: 1,
    type: 1,
    key: '',
    name: 'Listed channel',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    setting,
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <NameCell channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

test('a restricted channel lists client names and custom values under its name', () => {
  renderNameCell('{"allowed_user_agents":["claude-cli","my-agent"]}')

  expect(screen.getByText('Listed channel')).toBeVisible()
  expect(screen.getByText('Only for Claude Code, my-agent')).toBeVisible()
})

test.each(['', '{}', '{"allowed_user_agents":[]}'])(
  'a channel open to every client shows no client line: %j',
  (setting) => {
    renderNameCell(setting)

    expect(screen.getByText('Listed channel')).toBeVisible()
    expect(screen.queryByText(/Only for/)).not.toBeInTheDocument()
  }
)
