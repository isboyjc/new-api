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
import { useQuery, useQueryClient } from '@tanstack/react-query'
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
import { toIntlLocale } from '@/i18n/languages'
import dayjs from '@/lib/dayjs'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  getChannelAnalysis,
  type AnalysisCoverage,
  type AnalysisRow,
} from './api'
import { AnalysisFilters } from './components/analysis-filters'
import { AnalysisTable } from './components/analysis-table'
import { filterAnalysisRows } from './lib/filters'

const route = getRouteApi('/_authenticated/channels/analysis')
const defaultWindowSeconds = 3600

function getCoveragePercent(coverage: AnalysisCoverage) {
  if (coverage.missing_seconds === 0) return 100
  return Math.min(
    99.9,
    (100 * coverage.covered_seconds) /
      (coverage.covered_seconds + coverage.missing_seconds)
  )
}

export function ChannelAnalysis() {
  const { t, i18n } = useTranslation()
  const search = route.useSearch()
  const navigate = route.useNavigate()
  const queryClient = useQueryClient()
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
    success_rate_below: view === 'model' ? successRateBelow : undefined,
    ttft_p95_above: view === 'model' ? ttftP95Above : undefined,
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
  const coverage = result?.coverage
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const successRateUnavailable =
    result != null && (!result.error_logs || !result.consume_logs)
  const successThreshold = successRateUnavailable ? undefined : successRateBelow
  const filteringMetrics =
    successThreshold !== undefined || ttftP95Above !== undefined
  const rows = useMemo(() => {
    if (!result) return []
    if (view === 'model') return result.rows
    return filterAnalysisRows(result.rows, successThreshold, ttftP95Above)
  }, [result, view, successThreshold, ttftP95Above])
  const refresh = () => void query.refetch()
  async function loadDetails(row: AnalysisRow) {
    if (!result) return { children: [] }
    const params = {
      view,
      start_timestamp: result.start_timestamp,
      end_timestamp: result.end_timestamp,
      channel: row.channel_id,
      detail_model: view === 'model' ? row.name : undefined,
      details: true,
    }
    const detail = await queryClient.fetchQuery({
      queryKey: ['channel-analysis', 'details', params],
      queryFn: ({ signal }) => getChannelAnalysis(params, signal),
      retry: false,
      meta: { errorToast: false },
    })
    const incomplete =
      detail.coverage &&
      coverage &&
      detail.coverage.covered_seconds < coverage.covered_seconds
    return {
      children: detail.rows[0]?.children ?? [],
      coveragePercent:
        incomplete && detail.coverage
          ? getCoveragePercent(detail.coverage)
          : undefined,
    }
  }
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
          loadDetails={loadDetails}
          expandGroups={view === 'model' && filteringMetrics}
          filters={filters}
          placeholder={result ? undefined : placeholder}
          note={
            result && (
              <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-xs leading-5'>
                <div className='flex flex-wrap items-center gap-x-3'>
                  {coverage && (
                    <span
                      role='status'
                      className={cn(
                        coverage.missing_seconds > 0 && 'text-destructive'
                      )}
                    >
                      {t('Data coverage: {{percent}}%', {
                        percent: formatNumber(
                          getCoveragePercent(coverage),
                          locale
                        ),
                      })}
                      {coverage.backfilling &&
                        ` · ${t('Filling analysis history')}`}
                    </span>
                  )}
                  {!!coverage?.updated_at && (
                    <span>
                      {t('Rollups updated {{time}}', {
                        time: dayjs
                          .unix(coverage.updated_at)
                          .format('MM/DD HH:mm'),
                      })}
                    </span>
                  )}
                  {!!coverage?.grains?.length && (
                    <span>
                      {t('Rollup granularity: {{grains}}', {
                        grains: coverage.grains
                          .map((grain) => {
                            if (grain === 300) return t('5 minutes')
                            if (grain === 3600) return t('Hourly')
                            return t('Daily')
                          })
                          .join(' / '),
                      })}
                    </span>
                  )}
                  {coverage?.aligned_start && coverage.aligned_end ? (
                    <Button
                      variant='outline'
                      size='xs'
                      onClick={() => {
                        void navigate({
                          search: {
                            ...search,
                            start: coverage.aligned_start,
                            end: coverage.aligned_end,
                          },
                        })
                      }}
                    >
                      {t('Align to rollup bounds')}
                    </Button>
                  ) : null}
                  {coverage?.concurrency_unavailable && (
                    <span role='status'>{t('Concurrency unavailable.')}</span>
                  )}
                  {coverage?.approximate && (
                    <span>
                      {t(
                        'Percentiles and peak concurrency may be approximate.'
                      )}
                    </span>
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
                </div>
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
