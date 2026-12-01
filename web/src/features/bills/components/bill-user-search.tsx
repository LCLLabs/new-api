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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { searchUsers } from '@/features/users/api'
import { useDebounce } from '@/hooks/use-debounce'
import { requireServerSuccess } from '@/lib/server-error-message'

export function BillUserSearch(props: {
  userId?: number
  username?: string
  onChange: (user: { id: number; username: string } | undefined) => void
}) {
  const { t } = useTranslation()
  const [keyword, setKeyword] = useState('')
  const debounced = useDebounce(keyword.trim(), 300)
  const query = useQuery({
    queryKey: ['bill-user-search', debounced],
    enabled: debounced.length > 0,
    queryFn: async () => {
      const response = requireServerSuccess(
        await searchUsers({ keyword: debounced, page_size: 8 })
      )
      return response.data?.items ?? []
    },
  })
  const results = query.data ?? []
  let subject = ''
  if (props.userId && props.username) {
    subject = t('Viewing {{username}} (#{{id}})', {
      username: props.username,
      id: props.userId,
    })
  } else if (props.userId) {
    subject = t('User #{{id}}', { id: props.userId })
  }

  return (
    <div className='flex min-w-0 flex-col gap-1 text-xs'>
      <span className='text-muted-foreground'>{t('User')}</span>
      {subject ? (
        <div className='flex items-center gap-2'>
          <span className='text-sm'>{subject}</span>
          <Button
            variant='ghost'
            size='sm'
            onClick={() => props.onChange(undefined)}
          >
            {t('Clear')}
          </Button>
        </div>
      ) : null}
      <div className='relative max-w-sm'>
        <Input
          value={keyword}
          aria-label={t('Search by username')}
          placeholder={t('Search by username')}
          onChange={(event) => setKeyword(event.target.value)}
        />
        {debounced ? (
          <div className='bg-popover absolute z-20 mt-1 max-h-60 w-full overflow-y-auto rounded-lg border p-1 shadow-md'>
            {query.isError ? (
              <p className='text-muted-foreground px-2 py-1.5'>{t('No users')}</p>
            ) : null}
            {!query.isError && results.length === 0 && !query.isFetching ? (
              <p className='text-muted-foreground px-2 py-1.5'>{t('No users')}</p>
            ) : null}
            {results.map((user) => (
              <button
                key={user.id}
                type='button'
                className='hover:bg-accent flex w-full items-center rounded-md px-2 py-1.5 text-left text-sm'
                onClick={() => {
                  props.onChange({ id: user.id, username: user.username })
                  setKeyword('')
                }}
              >
                {user.username} (#{user.id})
              </button>
            ))}
          </div>
        ) : null}
      </div>
    </div>
  )
}
