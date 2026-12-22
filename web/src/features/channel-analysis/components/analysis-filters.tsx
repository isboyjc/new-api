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
import { getRouteApi } from '@tanstack/react-router'
import { RotateCcw, Search } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Label } from '@/components/ui/label'
import { getNameRuleOptions } from '@/features/models/constants'
import { CompactDateTimeRangePicker } from '@/features/usage-logs/components/compact-date-time-range-picker'
import dayjs from '@/lib/dayjs'

const route = getRouteApi('/_authenticated/channels/analysis')

export function AnalysisFilters(props: {
  start: number
  end: number
  successRateUnavailable: boolean
}) {
  const { t } = useTranslation()
  const search = route.useSearch()
  const navigate = route.useNavigate()
  const form = useRef<HTMLFormElement>(null)
  const id = useId()
  const [channel, setChannel] = useState(
    search.channel?.toString() ?? search.keyword ?? ''
  )
  const [model, setModel] = useState(search.model ?? '')
  const [modelRule, setModelRule] = useState(search.modelRule)
  const [successRateBelow, setSuccessRateBelow] = useState(
    search.successRateBelow?.toString() ?? ''
  )
  const [ttftP95Above, setTtftP95Above] = useState(
    search.ttftP95Above?.toString() ?? ''
  )

  function apply(start = search.start, end = search.end) {
    const keyword = channel.trim()
    const channelId = /^#?[1-9]\d*$/.test(keyword)
      ? Number(keyword.replace('#', ''))
      : undefined
    void navigate({
      search: {
        view: search.view,
        channel: channelId,
        keyword: channelId ? undefined : keyword || undefined,
        model: model.trim() || undefined,
        modelRule: model.trim() ? modelRule : undefined,
        start,
        end,
        successRateBelow:
          successRateBelow === '' ? undefined : Number(successRateBelow),
        ttftP95Above: ttftP95Above === '' ? undefined : Number(ttftP95Above),
      },
    })
  }

  return (
    <form
      ref={form}
      aria-label={t('Filters')}
      className='flex max-w-full min-w-0 flex-auto flex-wrap items-center gap-1.5 max-md:basis-full'
      onSubmit={(event) => {
        event.preventDefault()
        apply()
      }}
    >
      <Input
        className='w-32 max-w-full'
        aria-label={t('Channel name or ID')}
        placeholder={t('Channel name or ID')}
        value={channel}
        maxLength={128}
        onChange={(event) => setChannel(event.target.value)}
      />
      <div className='flex w-36 max-w-full min-w-0 items-center gap-1.5'>
        <Input
          className='min-w-0'
          aria-label={t('Model name')}
          placeholder={t('Model name')}
          value={model}
          maxLength={255}
          onChange={(event) => {
            setModel(event.target.value)
            setModelRule(undefined)
          }}
        />
        {modelRule !== undefined && (
          <span className='text-muted-foreground max-w-24 truncate text-xs'>
            {getNameRuleOptions(t)[modelRule].label}
          </span>
        )}
      </div>
      <CompactDateTimeRangePicker
        className='min-h-8 w-60 max-w-full min-w-0 text-xs max-sm:h-auto'
        shortLabel
        start={dayjs.unix(props.start).toDate()}
        end={dayjs.unix(props.end).toDate()}
        onChange={(range) => {
          if (
            !range.start ||
            !range.end ||
            range.start >= range.end ||
            +range.start >= Date.now()
          ) {
            toast.error(t('Invalid time range'))
            return
          }
          if (form.current?.reportValidity()) {
            apply(dayjs(range.start).unix(), dayjs(range.end).unix())
          }
        }}
      />
      <InputGroup className='w-auto max-w-full'>
        <InputGroupAddon className='min-w-0 px-1.5 py-0'>
          <Label
            htmlFor={`${id}-success`}
            className='text-xs leading-tight font-normal whitespace-nowrap'
            title={t('Success rate below (%)')}
          >
            {t('Success % <')}
          </Label>
        </InputGroupAddon>
        <InputGroupInput
          id={`${id}-success`}
          className='w-14 flex-none px-1.5 tabular-nums'
          aria-label={t('Success rate below (%)')}
          type='number'
          inputMode='decimal'
          min={0}
          max={100}
          step='any'
          disabled={props.successRateUnavailable}
          value={successRateBelow}
          onChange={(event) => setSuccessRateBelow(event.target.value)}
        />
      </InputGroup>
      <InputGroup className='w-auto max-w-full'>
        <InputGroupAddon className='min-w-0 px-1.5 py-0'>
          <Label
            htmlFor={`${id}-ttft`}
            className='text-xs leading-tight font-normal whitespace-nowrap'
            title={t('P95 TTFT above (s)')}
          >
            {t('P95 TTFT (s) >')}
          </Label>
        </InputGroupAddon>
        <InputGroupInput
          id={`${id}-ttft`}
          className='w-14 flex-none px-1.5 tabular-nums'
          aria-label={t('P95 TTFT above (s)')}
          type='number'
          inputMode='decimal'
          min={0}
          step='any'
          value={ttftP95Above}
          onChange={(event) => setTtftP95Above(event.target.value)}
        />
      </InputGroup>
      <div className='flex items-center gap-1'>
        <Button
          type='submit'
          size='icon'
          variant='outline'
          aria-label={t('Search')}
          title={t('Search')}
        >
          <Search />
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          aria-label={t('Reset')}
          title={t('Reset')}
          onClick={() => {
            setChannel('')
            setModel('')
            setModelRule(undefined)
            setSuccessRateBelow('')
            setTtftP95Above('')
            void navigate({ search: { view: search.view } })
          }}
        >
          <RotateCcw />
        </Button>
      </div>
    </form>
  )
}
