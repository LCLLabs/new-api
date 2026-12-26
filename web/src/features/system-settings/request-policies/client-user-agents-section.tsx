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
import { zodResolver } from '@hookform/resolvers/zod'
import { Plus, Trash2 } from 'lucide-react'
import { useMemo } from 'react'
import { useFieldArray, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import { SettingsForm } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useResetForm } from '../hooks/use-reset-form'
import { useUpdateOption } from '../hooks/use-update-option'

export const CLIENT_USER_AGENTS_OPTION_KEY = 'client_user_agent_setting.clients'

type ClientRow = { name: string; value: string }

const createClientsSchema = (t: (key: string) => string) =>
  z.object({
    clients: z
      .array(
        z.object({
          name: z.string().trim().min(1, t('Enter a client name')),
          value: z.string().trim().min(1, t('Enter a User-Agent value')),
        })
      )
      .superRefine((clients, ctx) => {
        const seen = new Set<string>()
        clients.forEach((client, index) => {
          const value = client.value.trim().toLowerCase()
          if (!value) return
          if (seen.has(value)) {
            ctx.addIssue({
              code: 'custom',
              path: [index, 'value'],
              message: t('This User-Agent value is already listed'),
            })
          }
          seen.add(value)
        })
      }),
  })

type ClientsFormValues = z.infer<ReturnType<typeof createClientsSchema>>

// The saved option is a JSON list; entries that are not a name and a value
// are dropped rather than shown as broken rows.
function parseClients(value: string): ClientRow[] {
  try {
    const parsed: unknown = JSON.parse(value || '[]')
    if (!Array.isArray(parsed)) return []
    return parsed.flatMap((item) =>
      item &&
      typeof item.name === 'string' &&
      typeof item.value === 'string'
        ? [{ name: item.name, value: item.value }]
        : []
    )
  } catch {
    return []
  }
}

type ClientUserAgentsSectionProps = {
  /** JSON list saved under CLIENT_USER_AGENTS_OPTION_KEY. */
  value: string
}

export function ClientUserAgentsSection(props: ClientUserAgentsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const defaultValues = useMemo(
    () => ({ clients: parseClients(props.value) }),
    [props.value]
  )

  const form = useForm<ClientsFormValues>({
    resolver: zodResolver(createClientsSchema(t)),
    defaultValues,
  })
  useResetForm(form, defaultValues)
  const rows = useFieldArray({ control: form.control, name: 'clients' })

  const onSubmit = async (values: ClientsFormValues) => {
    const clients = values.clients.map((client) => ({
      name: client.name.trim(),
      value: client.value.trim(),
    }))
    await updateOption.mutateAsync({
      key: CLIENT_USER_AGENTS_OPTION_KEY,
      value: JSON.stringify(clients),
    })
  }

  return (
    <SettingsSection title={t('Client User-Agents')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)} autoComplete='off'>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
            saveLabel='Save clients'
          />
          <p className='text-muted-foreground text-sm'>
            {t(
              "Clients added here appear in every channel's Allowed User-Agents list next to the built-in ones. A channel keeps the values it saved, so editing this list does not change saved channels."
            )}
          </p>

          {rows.fields.length === 0 && (
            <p className='text-muted-foreground text-sm'>
              {t('No clients added yet')}
            </p>
          )}

          {rows.fields.map((row, index) => (
            <div key={row.id} className='flex items-start gap-2'>
              <FormField
                control={form.control}
                name={`clients.${index}.name`}
                render={({ field }) => (
                  <FormItem className='flex-1'>
                    <FormControl>
                      <Input
                        {...field}
                        aria-label={t('Client name')}
                        placeholder={t('Client name')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name={`clients.${index}.value`}
                render={({ field }) => (
                  <FormItem className='flex-1'>
                    <FormControl>
                      <Input
                        {...field}
                        className='font-mono'
                        aria-label={t('User-Agent value')}
                        placeholder={t('User-Agent value')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <Button
                type='button'
                variant='ghost'
                size='icon'
                aria-label={t('Delete client')}
                onClick={() => rows.remove(index)}
              >
                <Trash2 className='h-4 w-4' aria-hidden='true' />
              </Button>
            </div>
          ))}

          <div>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => rows.append({ name: '', value: '' })}
            >
              <Plus className='h-4 w-4' aria-hidden='true' />
              {t('Add client')}
            </Button>
          </div>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
