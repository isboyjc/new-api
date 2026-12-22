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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { Route as LegacyAnalysisRoute } from '@/routes/_authenticated/channel-analysis'

import { ChannelAnalysis } from '..'
import type { AnalysisRow } from '../api'
import { AnalysisTable } from '../components/analysis-table'
import { analysisSearchSchema } from '../lib/search'

const base: AnalysisRow = {
  name: 'gpt-a',
  total: 15,
  success: 15,
  failure: 0,
  client_errors: 0,
  cancelled: 0,
  interrupted: 0,
  input_tokens: 450,
  output_tokens: 165,
  charged_quota: 500_000,
  refunded_quota: 0,
  success_rate: 100,
  cache_hit_rate: null,
  input: [20, 30, 40],
  output: [10, 11, 12],
  ttft_ms: [400, 500, 600],
  tpot_ms: [10, 20, 30],
  e2e_ms: [1000, 1200, 1400],
  tps: null,
  average: null,
  peak: null,
  timed_attempts: 0,
  rpm: 1.5,
}
const rows = [
  { ...base, channel_id: 2, name: 'West', children: [base] },
  {
    ...base,
    channel_id: 3,
    name: 'East',
    success_rate: 80,
    failure: 3,
    success: 12,
    children: [{ ...base, name: 'other' }],
  },
]

const metricRows: AnalysisRow[] = [
  { ...rows[0], ttft_ms: [1000, 3500, 4000] },
  { ...rows[1], ttft_ms: [1000, 3300, 4000] },
  {
    ...base,
    name: 'Boundary',
    channel_id: 4,
    success_rate: 98,
    ttft_ms: [1000, 3000, 4000],
  },
  {
    ...base,
    name: 'No stream',
    channel_id: 5,
    success_rate: 97.5,
    ttft_ms: null,
  },
  {
    ...base,
    name: 'No success rate',
    channel_id: 6,
    success_rate: null,
    ttft_ms: [1000, 3600, 4000],
  },
]

const clients: QueryClient[] = []
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
})

it('compares selected children across groups, preserving the parent names, and clears selection', async () => {
  const user = userEvent.setup()
  render(
    <AnalysisTable rows={rows} view='channel' filters={null} note={null} />
  )
  const table = screen.getByRole('table')
  expect(table.parentElement).toHaveClass('overflow-auto')
  expect(within(table).getByText('Channel / Model')).toHaveClass(
    'sticky',
    'left-0'
  )
  expect(table.querySelector('thead')).toHaveClass('sticky', 'top-0')
  const expand = screen.getByRole('button', { name: 'Expand: West #2' })
  expand.focus()
  await user.keyboard('{Enter}')
  expect(expand).toHaveAttribute('aria-expanded', 'true')
  await user.click(screen.getByRole('button', { name: 'Expand: East #3' }))
  await user.click(screen.getByRole('checkbox', { name: 'Select row: gpt-a' }))
  await user.click(screen.getByRole('checkbox', { name: 'Select row: other' }))
  await user.click(screen.getByRole('button', { name: 'Compare (2)' }))
  expect(screen.getByText('West #2 / gpt-a')).toBeVisible()
  expect(screen.getByText('East #3 / other')).toBeVisible()
  expect(screen.queryByText('West')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Clear selection' }))
  expect(screen.getByText('West')).toBeVisible()
  expect(screen.queryByRole('button', { name: /Compare/ })).toBeNull()
})

it('restores group navigation when the last compared row is unchecked', async () => {
  const user = userEvent.setup()
  render(
    <AnalysisTable rows={rows} view='channel' filters={null} note={null} />
  )
  await user.click(
    screen.getByRole('checkbox', { name: 'Select row: West #2' })
  )
  await user.click(screen.getByRole('button', { name: 'Compare (1)' }))
  await user.click(
    screen.getByRole('checkbox', { name: 'Select row: West #2' })
  )
  expect(screen.getByRole('button', { name: 'Expand: East #3' })).toBeVisible()
  await user.click(
    screen.getByRole('checkbox', { name: 'Select row: East #3' })
  )
  expect(screen.getByRole('button', { name: 'Compare (1)' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
})

it('paginates a large model group with its model name and compares channels from both pages', async () => {
  const user = userEvent.setup()
  const channels = Array.from({ length: 31 }, (_, i) => ({
    ...base,
    channel_id: i + 1,
    name: `Pool ${i + 1}`,
  }))
  render(
    <AnalysisTable
      rows={[{ ...base, children: channels }]}
      view='model'
      filters={null}
      note={null}
    />
  )
  expect(screen.queryByText('Pool 31')).toBeNull()
  await user.click(
    screen.getByRole('checkbox', { name: 'Select row: Pool 1 #1' })
  )
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  expect(screen.getByText('gpt-a')).toBeVisible()
  await user.click(
    screen.getByRole('checkbox', { name: 'Select row: Pool 31 #31' })
  )
  await user.click(screen.getByRole('button', { name: 'Compare (2)' }))
  expect(screen.getByText('gpt-a / Pool 1 #1')).toBeVisible()
  expect(screen.getByText('gpt-a / Pool 31 #31')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Clear selection' }))
  await user.click(screen.getByRole('button', { name: 'Collapse: gpt-a' }))
  expect(screen.getByRole('button', { name: 'Expand: gpt-a' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Go to next page' })).toBeDisabled()
})

it('keeps the ID visible next to a truncated channel name', () => {
  const name = 'Long channel name '.repeat(5).trim()
  render(
    <AnalysisTable
      rows={[{ ...base, name, channel_id: 123 }]}
      view='channel'
      filters={null}
      note={null}
    />
  )
  expect(screen.getByText(name)).toHaveClass('truncate')
  expect(screen.getByText('#123')).toHaveClass('shrink-0')
  expect(
    screen.getByRole('checkbox', { name: `Select row: ${name} #123` })
  ).toBeVisible()
})

it('sorts selected models across different channels and puts missing samples last', async () => {
  const user = userEvent.setup()
  const data = [
    { ...rows[0], children: [{ ...base, name: 'slow', ttft_ms: null }] },
    { ...rows[1], children: [base] },
  ]
  render(
    <AnalysisTable rows={data} view='channel' filters={null} note={null} />
  )
  for (const name of ['West #2', 'East #3']) {
    await user.click(screen.getByRole('button', { name: `Expand: ${name}` }))
  }
  for (const name of ['slow', 'gpt-a']) {
    await user.click(
      screen.getByRole('checkbox', { name: `Select row: ${name}` })
    )
  }
  await user.click(screen.getByRole('button', { name: 'Compare (2)' }))
  await user.click(screen.getByRole('button', { name: 'TTFT P95' }))
  expect(screen.getAllByRole('checkbox')[0]).toHaveAccessibleName(
    'Select row: East #3 / gpt-a'
  )
  await user.click(screen.getByRole('button', { name: 'TTFT P95' }))
  expect(screen.getAllByRole('checkbox')[1]).toHaveAccessibleName(
    'Select row: West #2 / slow'
  )
})

it('sorts rows by success rate, toggles heat and hides all percentiles for a metric', async () => {
  const user = userEvent.setup()
  render(
    <AnalysisTable rows={rows} view='channel' filters={null} note={null} />
  )
  const sort = screen.getByRole('button', { name: 'Success rate' })
  await user.click(sort)
  await user.click(sort)
  expect(sort.closest('th')).toHaveAttribute('aria-sort', 'ascending')
  expect(screen.getAllByRole('checkbox')[0]).toHaveAccessibleName(
    'Select row: East #3'
  )
  expect(screen.getByText('80%').closest('td')).toHaveClass('bg-destructive/10')
  await user.click(
    screen.getByRole('switch', { name: 'Highlight differences' })
  )
  expect(screen.getByText('80%').closest('td')).not.toHaveClass(
    'bg-destructive/10'
  )
  await user.click(screen.getByRole('switch', { name: 'Show channel names' }))
  expect(screen.queryByText('East')).toBeNull()
  expect(screen.getByText('#3')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Columns' }))
  await user.click(
    await screen.findByRole('menuitemcheckbox', { name: 'TTFT' })
  )
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('button', { name: /TTFT P/ })).toBeNull()
  expect(screen.getByRole('button', { name: 'TPOT P95' })).toBeVisible()
})

function renderAnalysis(initialEntry = '/channels/analysis?channel=2') {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const analysis = createRoute({
    getParentRoute: () => auth,
    path: 'channels/analysis',
    component: ChannelAnalysis,
    validateSearch: analysisSearchSchema,
  })
  const legacy = createRoute({
    getParentRoute: () => auth,
    path: 'channel-analysis/',
    validateSearch: analysisSearchSchema,
    beforeLoad: ({ search }) =>
      LegacyAnalysisRoute.options.beforeLoad?.({ search } as never),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([analysis, legacy])]),
    history: createMemoryHistory({
      initialEntries: [initialEntry],
    }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return router
}

const completeCoverage = {
  available_from: 100,
  aggregated_until: 161,
  updated_at: 460,
  covered_seconds: 61,
  aggregated_seconds: 61,
  missing_seconds: 0,
  backfilling: false,
  approximate: false,
  grains: [] as number[],
  aligned_start: undefined as number | undefined,
  aligned_end: undefined as number | undefined,
  concurrency_unavailable: false,
}

function analysisResponse(
  analysisRows: AnalysisRow[],
  coverage = completeCoverage
) {
  return {
    data: {
      success: true,
      data: {
        rows: analysisRows,
        consume_logs: true,
        error_logs: true,
        start_timestamp: 100,
        end_timestamp: 160,
        concurrency_observed_until: 460,
        coverage,
      },
    },
  }
}

it('shows partial history coverage, update time, and aggregated usage columns', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(
    analysisResponse(rows, {
      ...completeCoverage,
      covered_seconds: 30,
      missing_seconds: 31,
      backfilling: true,
      approximate: true,
    })
  )
  renderAnalysis('/channels/analysis')
  expect(await screen.findByText(/Filling analysis history/)).toHaveTextContent(
    'Data coverage: 49.18%'
  )
  expect(screen.getByText(/^Rollups updated/)).toBeVisible()
  expect(
    screen.getByText('Percentiles and peak concurrency may be approximate.')
  ).toBeVisible()
  for (const name of [
    'Total input tokens',
    'Total output tokens',
    'Usage charges',
    'Refund',
  ]) {
    expect(screen.getByRole('columnheader', { name })).toBeVisible()
  }
})

it('loads only the expanded group using the overview time range', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockImplementation(async (_, config) => {
    const channel = (config?.params as { channel?: number } | undefined)
      ?.channel
    if (channel === 2) return analysisResponse([rows[0]])
    return analysisResponse([
      { ...rows[0], children: undefined, has_children: true },
      { ...rows[1], children: undefined, has_children: true },
    ])
  })
  renderAnalysis('/channels/analysis')
  const expand = await screen.findByRole('button', { name: 'Expand: West #2' })
  expect(screen.queryByText('gpt-a')).toBeNull()
  await user.click(expand)
  expect(await screen.findByText('gpt-a')).toBeVisible()
  expect(screen.queryByText('other')).toBeNull()
  expect(get).toHaveBeenLastCalledWith(
    '/api/channel/analysis',
    expect.objectContaining({
      params: expect.objectContaining({
        details: true,
        channel: 2,
        start_timestamp: 100,
        end_timestamp: 160,
      }),
    })
  )
})

it('reports a coverage gap when loading group details covers less than the overview', async () => {
  const user = userEvent.setup()
  const overview = { ...rows[0], children: undefined, has_children: true }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(analysisResponse([overview]))
    .mockResolvedValueOnce(
      analysisResponse([rows[0]], {
        ...completeCoverage,
        covered_seconds: 30,
        missing_seconds: 31,
      })
    )
  renderAnalysis('/channels/analysis')
  await user.click(
    await screen.findByRole('button', { name: 'Expand: West #2' })
  )

  expect(await screen.findByText('gpt-a')).toBeVisible()
  const parent = screen.getByRole('row', { name: /West/ })
  expect(within(parent).getByRole('status')).toHaveTextContent('49.18%')
})

it('uses server bucket boundaries when an edge is missing', async () => {
  const user = userEvent.setup()
  const coverage = {
    ...completeCoverage,
    grains: [3600],
    missing_seconds: 60,
    aligned_start: 100,
    aligned_end: 3699,
    concurrency_unavailable: true,
  }
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(analysisResponse(rows, coverage))
  const router = renderAnalysis('/channels/analysis?start=101&end=3699')
  expect(await screen.findByText('Concurrency unavailable.')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Align to rollup bounds' })
  )
  expect(router.state.location.search).toEqual({ start: 100, end: 3699 })
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/channel/analysis',
      expect.objectContaining({
        params: expect.objectContaining({
          start_timestamp: 100,
          end_timestamp: 3699,
        }),
      })
    )
  )
})

it('keeps all filter controls in a shared wrapping row', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(analysisResponse(metricRows))
  renderAnalysis('/channels/analysis')
  const filters = await screen.findByRole('form', { name: 'Filters' })

  expect(filters).toHaveClass('flex', 'flex-wrap', 'items-center')
  expect(filters).not.toHaveClass('flex-col')
  expect(
    within(filters).getByRole('textbox', { name: 'Channel name or ID' })
  ).toBeVisible()
  expect(
    within(filters).getByRole('textbox', { name: 'Model name' })
  ).toBeVisible()
  for (const name of ['Success rate below (%)', 'P95 TTFT above (s)']) {
    const input = within(filters).getByRole('spinbutton', { name })
    const field = input.closest('[data-slot="input-group"]')
    expect(field?.parentElement).toBe(filters)
  }
  expect(within(filters).getByRole('button', { name: 'Search' })).toBeVisible()
  expect(within(filters).getByRole('button', { name: 'Reset' })).toBeVisible()
})

it('applies either metric threshold independently and excludes its boundary and missing samples', async () => {
  const user = userEvent.setup()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(analysisResponse(metricRows))
  const router = renderAnalysis('/channels/analysis')
  expect(await screen.findByText('Boundary')).toBeVisible()
  const params = get.mock.calls[0][1]?.params as {
    start_timestamp: number
    end_timestamp: number
  }
  expect(params.end_timestamp - params.start_timestamp + 1).toBe(3600)

  const successLabel = 'Success rate below (%)'
  const ttftLabel = 'P95 TTFT above (s)'
  await user.type(
    screen.getByRole('spinbutton', { name: successLabel }),
    '98{Enter}'
  )
  expect(screen.getByText('East')).toBeVisible()
  expect(screen.getByText('No stream')).toBeVisible()
  expect(screen.queryByText('West')).toBeNull()
  expect(screen.queryByText('Boundary')).toBeNull()
  expect(screen.queryByText('No success rate')).toBeNull()

  await user.clear(screen.getByRole('spinbutton', { name: successLabel }))
  await user.type(screen.getByRole('spinbutton', { name: ttftLabel }), '3')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  expect(screen.getByText('East')).toBeVisible()
  expect(screen.getByText('West')).toBeVisible()
  expect(screen.getByText('No success rate')).toBeVisible()
  expect(screen.queryByText('Boundary')).toBeNull()
  expect(screen.queryByText('No stream')).toBeNull()
  expect(router.state.location.search).toEqual({ ttftP95Above: 3 })
  expect(get).toHaveBeenCalledTimes(1)
})

it('restores combined thresholds from a link and retains original model totals while filtering channels', async () => {
  const user = userEvent.setup()
  const modelRows = [
    { ...base, success_rate: 99, children: metricRows },
    { ...base, name: 'gpt-b', children: [metricRows[0]] },
  ]
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(analysisResponse(metricRows))
    .mockResolvedValueOnce(
      analysisResponse([{ ...modelRows[0], children: [metricRows[1]] }])
    )
    .mockResolvedValueOnce(analysisResponse(modelRows))
  const router = renderAnalysis(
    '/channels/analysis?successRateBelow=98&ttftP95Above=3.25'
  )
  expect(await screen.findByText('East')).toBeVisible()
  expect(screen.getByText('other')).toBeVisible()
  expect(screen.queryByText('West')).toBeNull()
  expect(screen.queryByText('No stream')).toBeNull()

  await user.click(screen.getByRole('tab', { name: 'By model' }))
  const model = await screen.findByRole('row', { name: /\bgpt-a\b.*99%/ })
  expect(model).toBeVisible()
  expect(screen.getByText('East')).toBeVisible()
  expect(screen.queryByText('West')).toBeNull()
  expect(screen.queryByText('No stream')).toBeNull()
  expect(screen.queryByText('gpt-b')).toBeNull()
  expect(get).toHaveBeenLastCalledWith(
    '/api/channel/analysis',
    expect.objectContaining({
      params: expect.objectContaining({
        view: 'model',
        success_rate_below: 98,
        ttft_p95_above: 3.25,
      }),
    })
  )
  expect(
    screen.getByRole('spinbutton', { name: 'Success rate below (%)' })
  ).toHaveValue(98)
  expect(
    screen.getByRole('spinbutton', { name: 'P95 TTFT above (s)' })
  ).toHaveValue(3.25)

  await user.click(screen.getByRole('button', { name: 'Reset' }))
  expect(await screen.findByText('gpt-b')).toBeVisible()
  expect(
    screen.getByRole('spinbutton', { name: 'Success rate below (%)' })
  ).toHaveValue(null)
  expect(
    screen.getByRole('spinbutton', { name: 'P95 TTFT above (s)' })
  ).toHaveValue(null)
  expect(router.state.location.search).toEqual({ view: 'model' })
})

it('ignores out-of-range thresholds in a link and rejects them when submitted', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue(analysisResponse(metricRows))
  const router = renderAnalysis(
    '/channels/analysis?successRateBelow=101&ttftP95Above=-1'
  )
  expect(await screen.findByText('Boundary')).toBeVisible()
  const success = screen.getByRole('spinbutton', {
    name: 'Success rate below (%)',
  })
  const ttft = screen.getByRole('spinbutton', { name: 'P95 TTFT above (s)' })
  expect(success).toHaveValue(null)
  expect(ttft).toHaveValue(null)
  const initialUrl = router.state.location.href

  await user.type(success, '98')
  await user.type(ttft, '-1')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  expect(ttft).toBeInvalid()
  expect(screen.getByText('Boundary')).toBeVisible()
  expect(router.state.location.href).toBe(initialUrl)

  await user.clear(ttft)
  await user.clear(success)
  await user.type(success, '0{Enter}')
  expect(await screen.findByText('No matching results')).toBeVisible()
  expect(router.state.location.search).toEqual({ successRateBelow: 0 })
})

it('redirects an old analysis link and keeps model edits made while results load', async () => {
  const user = userEvent.setup()
  const response = analysisResponse([base])
  let release!: (value: typeof response) => void
  const firstResult = new Promise<typeof response>((resolve) => {
    release = resolve
  })
  const get = vi
    .spyOn(api, 'get')
    .mockImplementationOnce(() => firstResult)
    .mockResolvedValue(response)
  const router = renderAnalysis(
    '/channel-analysis?view=model&model=gpt-a&modelRule=0'
  )
  expect(await screen.findByText('Exact Match')).toBeVisible()
  expect(router.state.location.pathname).toBe('/channels/analysis')
  expect(get).toHaveBeenLastCalledWith(
    '/api/channel/analysis',
    expect.objectContaining({
      params: expect.objectContaining({ model_name: 'gpt-a', model_rule: 0 }),
    })
  )
  const modelInput = screen.getByLabelText('Model name')
  await user.clear(modelInput)
  await user.type(modelInput, 'gpt-a-preview')
  release(response)
  await screen.findByRole('table', { name: 'Channel analysis' })
  expect(screen.getByRole('textbox', { name: 'Model name' })).toHaveValue(
    'gpt-a-preview'
  )
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/channel/analysis',
      expect.objectContaining({
        params: expect.objectContaining({
          model_name: 'gpt-a-preview',
          model_rule: undefined,
        }),
      })
    )
  )
  expect(screen.queryByText('Exact Match')).not.toBeInTheDocument()
})

it('links managed identities and labels zero samples and deleted channels', async () => {
  const idle = {
    ...base,
    total: 0,
    success: 0,
    success_rate: null,
    channel_id: 2,
    channel_status: 1,
    name: 'West',
  }
  const deleted = { ...base, channel_id: 9, name: '', historical: true }
  vi.spyOn(api, 'get').mockResolvedValue(
    analysisResponse([
      { ...base, model_managed: true, children: [idle, deleted] },
    ])
  )
  renderAnalysis('/channels/analysis?view=model')
  expect(await screen.findByRole('link', { name: 'gpt-a' })).toHaveAttribute(
    'href',
    '/models/metadata?modelName=gpt-a'
  )
  expect(screen.getByRole('link', { name: 'West' })).toHaveAttribute(
    'href',
    '/channels?channelId=2'
  )
  expect(screen.getByText('No samples')).toBeVisible()
  expect(screen.getByText('Deleted channel')).toBeVisible()
  expect(screen.queryByRole('link', { name: '#9' })).not.toBeInTheDocument()
})

it('loads a card deep link, switches to model view with the same ID and resets the filter', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockImplementation(async (_, config) => ({
    data: {
      success: true,
      data: {
        rows: (config?.params as { channel?: number } | undefined)?.channel
          ? [rows[0]]
          : [],
        consume_logs: true,
        error_logs: true,
        start_timestamp: 100,
        end_timestamp: 160,
        concurrency_observed_until: 460,
      },
    },
  }))
  const router = renderAnalysis()
  expect(await screen.findByText('gpt-a')).toBeVisible()
  expect(screen.getByLabelText('Channel name or ID')).toHaveValue('2')
  await user.click(screen.getByRole('tab', { name: 'By model' }))
  expect(await screen.findByText('Model / Channel')).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(
    '/api/channel/analysis',
    expect.objectContaining({
      params: expect.objectContaining({ channel: 2, view: 'model' }),
    })
  )
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  expect(await screen.findByText('No matching results')).toBeVisible()
  expect(router.state.location.search).not.toHaveProperty('channel')
})

it('keeps filters accessible during loading and suspends the success rate filter when error logs are off', async () => {
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.spyOn(api, 'get')
    .mockImplementationOnce(async () => {
      await gate
      throw new Error('Connection interrupted')
    })
    .mockResolvedValue({
      data: {
        success: true,
        data: {
          rows: [{ ...rows[0], success_rate: null }],
          consume_logs: true,
          error_logs: false,
          start_timestamp: 100,
          end_timestamp: 160,
          concurrency_observed_until: 460,
        },
      },
    })
  renderAnalysis('/channels/analysis?channel=2&successRateBelow=98')
  expect(await screen.findByText('Loading...')).toBeVisible()
  expect(screen.getByLabelText('Channel name or ID')).toHaveValue('2')
  expect(screen.getByRole('button', { name: 'Refresh' })).toBeDisabled()
  release()
  await userEvent
    .setup()
    .click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('gpt-a')).toBeVisible()
  expect(screen.getByRole('status')).toHaveTextContent(
    'Success rate is unavailable.'
  )
  expect(
    screen.getByRole('spinbutton', { name: 'Success rate below (%)' })
  ).toBeDisabled()
  expect(
    screen.getByRole('spinbutton', { name: 'P95 TTFT above (s)' })
  ).toBeEnabled()
})

it('updates formatted numbers on interface language changes and handles invalid locales', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {}, initAsync: false })
  render(
    <I18nextProvider i18n={i18n}>
      <AnalysisTable rows={[base]} view='model' filters={null} note={null} />
    </I18nextProvider>
  )
  for (const language of [
    'fr',
    'ru',
    'vi',
    'en',
    'zhCN',
    'zhTW',
    'ja',
    'invalid_locale',
  ]) {
    await i18n.changeLanguage(language)
    const expected = ['fr', 'ru', 'vi'].includes(language) ? '1,5' : '1.5'
    expect(await screen.findByText(expected)).toBeVisible()
  }
})
