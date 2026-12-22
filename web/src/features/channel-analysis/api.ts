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
import type { NameRule } from '@/features/models/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type AnalysisView = 'channel' | 'model'
type Percentiles = [number, number, number] | null

export type AnalysisRow = {
  name: string
  channel_id?: number
  channel_status?: number
  model_managed?: boolean
  historical?: boolean
  has_children?: boolean
  children?: AnalysisRow[]
  success: number
  failure: number
  client_errors: number
  total: number
  success_rate: number | null
  cache_hit_rate: number | null
  cancelled: number
  interrupted: number
  input_tokens: number
  output_tokens: number
  charged_quota: number
  refunded_quota: number
  input: Percentiles
  output: Percentiles
  ttft_ms: Percentiles
  tpot_ms: Percentiles
  e2e_ms: Percentiles
  tps: Percentiles
  peak: number | null
  average: number | null
  timed_attempts: number
  rpm: number
}

export type AnalysisCoverage = {
  available_from: number
  aggregated_until: number
  updated_at: number
  covered_seconds: number
  aggregated_seconds: number
  missing_seconds: number
  backfilling: boolean
  approximate: boolean
  concurrency_unavailable?: boolean
  grains?: number[]
  aligned_start?: number
  aligned_end?: number
}

type AnalysisResult = {
  rows: AnalysisRow[]
  start_timestamp: number
  end_timestamp: number
  concurrency_observed_until: number
  error_logs: boolean
  consume_logs: boolean
  coverage?: AnalysisCoverage
}

export async function getChannelAnalysis(
  params: {
    view: AnalysisView
    start_timestamp: number
    end_timestamp: number
    channel?: number
    keyword?: string
    model_name?: string
    model_rule?: NameRule
    details?: boolean
    detail_model?: string
    success_rate_below?: number
    ttft_p95_above?: number
  },
  signal: AbortSignal
): Promise<AnalysisResult> {
  const response = await api.get<{ success: boolean; data: AnalysisResult }>(
    '/api/channel/analysis',
    { params, signal, disableDuplicate: true }
  )
  return requireServerSuccess(response.data).data
}
