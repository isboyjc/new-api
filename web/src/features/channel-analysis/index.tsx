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
import { getRouteApi, Link } from '@tanstack/react-router'
import { Radio, RefreshCw } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button, buttonVariants } from '@/components/ui/button'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import dayjs from '@/lib/dayjs'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { getChannelAnalysis } from './api'
import { AnalysisFilters } from './components/analysis-filters'
import { AnalysisTable } from './components/analysis-table'
import { filterAnalysisRows } from './lib/filters'

const route = getRouteApi('/_authenticated/channels/analysis')
const defaultWindowSeconds = 3600

export function ChannelAnalysis() {
  const { t } = useTranslation()
  const search = route.useSearch()
  const navigate = route.useNavigate()
  const view = search.view ?? 'channel'
  const { successRateBelow, ttftP95Above } = search
  const requestFilters = {
    view,
    channel: search.channel,
    keyword: search.keyword,
    model_name: search.model,
    model_rule: search.model ? search.modelRule : undefined,
    start_timestamp: search.start,
    end_timestamp: search.end,
  }
  const query = useQuery({
    queryKey: ['channel-analysis', requestFilters],
    queryFn: ({ signal }) => {
      const end = requestFilters.end_timestamp ?? dayjs().unix()
      return getChannelAnalysis(
        {
          ...requestFilters,
          start_timestamp:
            requestFilters.start_timestamp ?? end - defaultWindowSeconds + 1,
          end_timestamp: end,
        },
        signal
      )
    },
    staleTime: 60000,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const result = query.isError ? undefined : query.data
  const successRateUnavailable =
    result != null && (!result.error_logs || !result.consume_logs)
  const successThreshold = successRateUnavailable ? undefined : successRateBelow
  const filteringMetrics =
    successThreshold !== undefined || ttftP95Above !== undefined
  const rows = useMemo(
    () =>
      result
        ? filterAnalysisRows(result.rows, view, successThreshold, ttftP95Above)
        : [],
    [result, view, successThreshold, ttftP95Above]
  )
  const refresh = () => void query.refetch()
  const end = search.end ?? result?.end_timestamp ?? dayjs().unix()
  const filters = (
    <AnalysisFilters
      start={
        search.start ??
        result?.start_timestamp ??
        end - defaultWindowSeconds + 1
      }
      end={end}
      successRateUnavailable={successRateUnavailable}
    />
  )
  const error = query.isError ? (
    <ErrorState
      description={getServerErrorMessage(query.error)}
      onRetry={refresh}
    />
  ) : null
  const placeholder = query.isPending ? <LoadingState /> : error
  return (
    <SectionPageLayout
      fixedContent
      contentClassName='flex flex-col gap-3 overflow-auto'
    >
      <SectionPageLayout.Title>
        <span className='flex items-center gap-2 tracking-normal'>
          {t('Channel analysis')}
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  variant='ghost'
                  size='icon-sm'
                  aria-label={t('Refresh')}
                  disabled={query.isFetching}
                  onClick={refresh}
                />
              }
            >
              <RefreshCw className={cn(query.isFetching && 'animate-spin')} />
            </TooltipTrigger>
            <TooltipContent>{t('Refresh')}</TooltipContent>
          </Tooltip>
        </span>
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Link
          to='/channels'
          className={buttonVariants({ variant: 'outline', size: 'sm' })}
        >
          <Radio data-icon='inline-start' />
          {t('Channels')}
        </Link>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <Tabs
          value={view}
          onValueChange={(value) => {
            void navigate({
              search: {
                ...search,
                view: value === 'model' ? 'model' : 'channel',
              },
            })
          }}
        >
          <TabsList variant='line' aria-label={t('Channel analysis')}>
            <TabsTrigger value='channel'>{t('By channel')}</TabsTrigger>
            <TabsTrigger value='model'>{t('By model')}</TabsTrigger>
          </TabsList>
        </Tabs>
        <AnalysisTable
          key={JSON.stringify(search)}
          rows={rows}
          view={view}
          expandGroups={view === 'model' && filteringMetrics}
          filters={filters}
          placeholder={result ? undefined : placeholder}
          note={
            result && (
              <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-xs leading-5'>
                <span>
                  {t(
                    'Each logged attempt counts separately. Success rate excludes client errors and cancellations.'
                  )}
                  {view === 'model' && filteringMetrics && (
                    <span className='ms-1'>
                      {t(
                        'Model totals are calculated before metric filtering.'
                      )}
                    </span>
                  )}
                  {successRateUnavailable && (
                    <span role='status' className='text-destructive ms-1'>
                      {t(
                        'Usage or error logging is off. Counts may be incomplete. Success rate is unavailable.'
                      )}
                    </span>
                  )}
                  <span className='ms-1'>
                    {t(
                      'Concurrency includes timed attempts logged through {{time}}.',
                      {
                        time: dayjs
                          .unix(result.concurrency_observed_until)
                          .format('MM/DD HH:mm:ss'),
                      }
                    )}
                  </span>
                </span>
                <span className='tabular-nums'>
                  {dayjs.unix(result.start_timestamp).format('MM/DD HH:mm')}
                  {' ~ '}
                  {dayjs.unix(result.end_timestamp).format('MM/DD HH:mm')}
                </span>
              </div>
            )
          }
        />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
