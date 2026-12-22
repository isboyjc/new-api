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
import type { TFunction } from 'i18next'

import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatCompactNumber, formatNumber } from '@/lib/format'

import type { AnalysisRow } from '../api'

type MetricKey = Exclude<
  keyof AnalysisRow,
  | 'name'
  | 'channel_id'
  | 'channel_status'
  | 'model_managed'
  | 'historical'
  | 'has_children'
  | 'children'
  | 'timed_attempts'
>
export type Metric = {
  key: MetricKey
  label: string
  unit?: 'seconds' | 'ms' | 'percent' | 'tokens' | 'quota'
  better?: 'higher' | 'lower'
  distributed?: boolean
  help?: string
}

export function analysisMetrics(t: TFunction): Metric[] {
  const concurrency = t(
    'Only attempts with millisecond start and end times count toward concurrency.'
  )
  return [
    { key: 'success', label: t('Success') },
    {
      key: 'failure',
      label: t('Failed'),
      help: t('Includes interrupted streams and upstream rate limits.'),
    },
    { key: 'client_errors', label: t('Client errors') },
    { key: 'total', label: t('Total') },
    {
      key: 'success_rate',
      label: t('Success rate'),
      unit: 'percent',
      better: 'higher',
      help: t(
        'Each logged attempt counts separately. Success rate excludes client errors and cancellations.'
      ),
    },
    {
      key: 'cache_hit_rate',
      label: t('Cache hit rate'),
      unit: 'percent',
      better: 'higher',
      help: t(
        'Share of successful requests with a cache read among those reporting cache usage.'
      ),
    },
    { key: 'cancelled', label: t('Cancelled') },
    { key: 'interrupted', label: t('Stream interruptions') },
    {
      key: 'input',
      label: t('Input tokens'),
      distributed: true,
      unit: 'tokens',
    },
    {
      key: 'output',
      label: t('Output tokens'),
      distributed: true,
      unit: 'tokens',
    },
    {
      key: 'ttft_ms',
      label: 'TTFT',
      distributed: true,
      unit: 'seconds',
      better: 'lower',
      help: t('Time to first token for successful streams.'),
    },
    {
      key: 'tpot_ms',
      label: 'TPOT',
      distributed: true,
      unit: 'ms',
      better: 'lower',
      help: t('Mean time per output token after the first token.'),
    },
    {
      key: 'e2e_ms',
      label: 'E2E',
      distributed: true,
      unit: 'seconds',
      better: 'lower',
      help: t('Successful attempt duration. Older logs have second precision.'),
    },
    {
      key: 'tps',
      label: t('Output tok/s'),
      distributed: true,
      better: 'higher',
      help: t('Output tokens per second after the first token.'),
    },
    { key: 'peak', label: t('Peak concurrency'), help: concurrency },
    { key: 'average', label: t('Average concurrency'), help: concurrency },
    {
      key: 'rpm',
      label: t('RPM'),
      help: t('Average logged attempts per minute of covered data.'),
    },
    { key: 'input_tokens', label: t('Total input tokens'), unit: 'tokens' },
    { key: 'output_tokens', label: t('Total output tokens'), unit: 'tokens' },
    { key: 'charged_quota', label: t('Usage charges'), unit: 'quota' },
    { key: 'refunded_quota', label: t('Refund'), unit: 'quota' },
  ]
}

export function metricColumns(metric: Metric) {
  return (metric.distributed ? ['P50', 'P95', 'P99'] : ['']).map(
    (percentile, index) => ({
      id: percentile ? `${metric.key}_${percentile}` : metric.key,
      percentile,
      metric,
      value: (row: AnalysisRow) => {
        const raw = row[metric.key]
        return Array.isArray(raw) ? raw[index] : (raw ?? undefined)
      },
    })
  )
}

export function formatMetric(
  metric: Metric,
  value: number | undefined,
  locale?: string
) {
  if (value === undefined) return '-'
  if (metric.unit === 'quota') return formatQuotaWithCurrency(value, { locale })
  if (metric.unit === 'seconds') {
    return value < 1000
      ? `${formatNumber(value, locale)}ms`
      : `${formatNumber(value / 1000, locale)}s`
  }
  if (metric.unit === 'ms') return `${formatNumber(value, locale)}ms`
  if (metric.unit === 'percent') return `${formatNumber(value, locale)}%`
  if (value > 0 && value < 0.01) return `<${formatNumber(0.01, locale)}`
  if (value >= 10000 || (metric.unit === 'tokens' && value >= 1000)) {
    return formatCompactNumber(value, locale)
  }
  return formatNumber(value, locale)
}

// A model is compared with its siblings, never with its parent aggregate.
export function metricHighlights(
  rows: AnalysisRow[],
  metrics: Metric[],
  flat: boolean
) {
  const highlights = new Map<AnalysisRow, Record<string, 'best' | 'worst'>>()
  const columns = metrics
    .filter((metric) => metric.better)
    .flatMap(metricColumns)
  function compare(group: AnalysisRow[]) {
    if (group.length < 2) return
    for (const column of columns) {
      let low = Infinity
      let high = -Infinity
      for (const row of group) {
        const value = column.value(row)
        if (value === undefined) continue
        low = Math.min(low, value)
        high = Math.max(high, value)
      }
      if (low >= high) continue
      for (const row of group) {
        const value = column.value(row)
        if (value !== low && value !== high) continue
        const marks = highlights.get(row) ?? {}
        const best = column.metric.better === 'higher' ? high : low
        marks[column.id] = value === best ? 'best' : 'worst'
        highlights.set(row, marks)
      }
    }
  }
  compare(rows)
  if (flat) return highlights
  for (const row of rows) {
    if (row.children) compare(row.children)
  }
  return highlights
}
