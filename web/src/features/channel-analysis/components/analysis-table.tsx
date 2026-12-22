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
import { Link } from '@tanstack/react-router'
import {
  functionalUpdate,
  getCoreRowModel,
  getExpandedRowModel,
  getPaginationRowModel,
  getSortedRowModel,
  useReactTable,
  type ColumnDef,
  type ExpandedState,
  type Row,
  type RowSelectionState,
  type Table as TableInstance,
} from '@tanstack/react-table'
import {
  Box,
  ChevronDown,
  ChevronRight,
  Eraser,
  Loader2,
  Radio,
} from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePagination,
  DataTableRow,
  TruncatedCell,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody } from '@/components/ui/table'
import { CHANNEL_STATUS } from '@/features/channels/constants'
import { getChannelStatusBadge } from '@/features/channels/lib/channel-utils'
import { MODELS_DEFAULT_SECTION } from '@/features/models/section-registry'
import { useMediaQuery } from '@/hooks'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { cn } from '@/lib/utils'

import type { AnalysisRow, AnalysisView } from '../api'
import {
  analysisMetrics,
  formatMetric,
  metricColumns,
  metricHighlights,
} from '../lib/metrics'
import { AnalysisHeader, MetricOptions } from './analysis-header'

type AnalysisTableProps = {
  rows: AnalysisRow[]
  view: AnalysisView
  expandGroups?: boolean
  loadDetails?: (row: AnalysisRow) => Promise<AnalysisDetails>
  filters: ReactNode
  placeholder?: ReactNode
  note: ReactNode
}

type AnalysisDetails = {
  children: AnalysisRow[]
  coveragePercent?: number
}

type AnalysisTableRow = AnalysisRow & { detailCoveragePercent?: number }

function RowIdentity(props: {
  row: Row<AnalysisRow>
  table: TableInstance<AnalysisRow>
  showNames: boolean
  comparing: boolean
  loading: boolean
  loadDetails?: (row: Row<AnalysisRow>) => void
}) {
  const { t, i18n } = useTranslation()
  const row = props.row
  const item: AnalysisTableRow = row.original
  const parent = props.comparing ? row.getParentRow()?.original : undefined
  const label = (value: AnalysisRow) => {
    if (!value.channel_id) return value.name || t('Unknown')
    const id = `#${value.channel_id}`
    return props.showNames && value.name ? `${value.name} ${id}` : id
  }
  const name = parent ? `${label(parent)} / ${label(item)}` : label(item)
  const separateId = item.channel_id && props.showNames && item.name && !parent
  const displayName = separateId ? item.name : name
  const currentChannel = item.channel_id && item.channel_status !== undefined
  let statusText: string | undefined
  if (item.historical) {
    statusText =
      item.channel_id && !currentChannel
        ? t('Deleted channel')
        : t('Historical binding')
  } else if (
    item.channel_status !== undefined &&
    item.channel_status !== CHANNEL_STATUS.ENABLED
  ) {
    statusText = t(getChannelStatusBadge(item.channel_status).label)
  } else if (item.total === 0) {
    statusText = t('No samples')
  }
  const coverageText =
    item.detailCoveragePercent !== undefined &&
    t('Data coverage: {{percent}}%', {
      percent: formatNumber(
        item.detailCoveragePercent,
        toIntlLocale(i18n.resolvedLanguage || i18n.language)
      ),
    })
  const provider = !item.channel_id && resolveModelProvider(item.name)
  const expandLabel = row.getIsExpanded() ? t('Collapse') : t('Expand')
  const ExpandIcon = row.getIsExpanded() ? ChevronDown : ChevronRight
  const linkClass = cn(
    'hover:text-primary block min-w-0 truncate underline decoration-current/35 underline-offset-2',
    !row.depth && 'font-semibold'
  )
  let identity = (
    <TruncatedCell
      className={cn('min-w-0', !row.depth && 'font-semibold!')}
      tooltipContent={name}
      tabIndex={0}
    >
      {displayName}
    </TruncatedCell>
  )
  if (currentChannel) {
    identity = (
      <Link
        to='/channels'
        search={{ channelId: item.channel_id }}
        className={linkClass}
        title={name}
      >
        {displayName}
      </Link>
    )
  } else if (!item.channel_id && item.model_managed) {
    identity = (
      <Link
        to='/models/$section'
        params={{ section: MODELS_DEFAULT_SECTION }}
        search={{ modelName: item.name }}
        className={linkClass}
        title={name}
      >
        {displayName}
      </Link>
    )
  }
  return (
    <div
      className={cn(
        'flex w-40 items-center gap-1.5 sm:w-72 2xl:w-88',
        row.depth && !props.comparing && 'ps-5 sm:ps-10'
      )}
    >
      <Checkbox
        aria-label={`${t('Select row')}: ${name}`}
        checked={row.getIsSelected()}
        onCheckedChange={(checked) => row.toggleSelected(checked)}
      />
      {row.getCanExpand() && !props.comparing && (
        <Button
          variant='ghost'
          size='icon-xs'
          aria-expanded={row.getIsExpanded()}
          aria-label={`${expandLabel}: ${name}`}
          aria-busy={props.loading || undefined}
          disabled={props.loading}
          onClick={() => {
            if (item.has_children && !item.children && props.loadDetails) {
              props.loadDetails(row)
              return
            }
            const table = props.table
            // Collapsing a repeated group header returns to its original page.
            if (table.getRowModel().rows[0]?.parentId === row.id) {
              const index = table
                .getPrePaginationRowModel()
                .rows.findIndex((entry) => entry.id === row.id)
              table.setPageIndex(
                Math.floor(index / table.getState().pagination.pageSize)
              )
            }
            row.toggleExpanded()
          }}
        >
          {props.loading ? (
            <Loader2 className='animate-spin' />
          ) : (
            <ExpandIcon />
          )}
        </Button>
      )}
      {item.channel_id && (
        <Radio
          className='text-muted-foreground hidden size-4 shrink-0 sm:block'
          aria-hidden
        />
      )}
      {!item.channel_id &&
        (provider ? (
          getLobeIcon(provider.icon, 16)
        ) : (
          <Box className='text-muted-foreground size-4 shrink-0' aria-hidden />
        ))}
      <div className='min-w-0'>
        <div className='flex min-w-0 items-baseline gap-1'>
          {identity}
          {separateId && (
            <span className='text-muted-foreground shrink-0 pe-1 text-xs!'>
              #{item.channel_id}
            </span>
          )}
        </div>
        {statusText && (
          <div
            className='text-muted-foreground truncate text-[11px] leading-3.5'
            title={statusText}
          >
            {statusText}
          </div>
        )}
        {coverageText && (
          <div
            role='status'
            className='text-destructive line-clamp-2 text-[11px] leading-3.5 whitespace-normal'
            title={coverageText}
          >
            {coverageText}
          </div>
        )}
      </div>
    </div>
  )
}

export function AnalysisTable(props: AnalysisTableProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const isMobile = useMediaQuery('(max-width: 640px)')
  const [highlight, setHighlight] = useState(true)
  const [showNames, setShowNames] = useState(true)
  const [compare, setCompare] = useState(false)
  const [expanded, setExpanded] = useState<ExpandedState>()
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [details, setDetails] = useState<Map<AnalysisRow, AnalysisDetails>>(
    () => new Map()
  )
  const [loadingId, setLoadingId] = useState<string>()
  const loadDetails = props.loadDetails
  const tableRows = useMemo(
    () =>
      props.rows.map((row): AnalysisTableRow => {
        const detail = details.get(row)
        return detail
          ? {
              ...row,
              children: detail.children,
              detailCoveragePercent: detail.coveragePercent,
            }
          : row
      }),
    [props.rows, details]
  )
  const metrics = useMemo(() => analysisMetrics(t), [t])
  const columns = useMemo<ColumnDef<AnalysisRow>[]>(
    () => [
      {
        id: 'name',
        enableHiding: false,
        cell: ({ row, table }) => (
          <RowIdentity
            row={row}
            table={table}
            showNames={showNames}
            comparing={compare}
            loading={loadingId === row.id}
            loadDetails={
              loadDetails &&
              ((target) => {
                if (loadingId) return
                setLoadingId(target.id)
                void loadDetails(target.original)
                  .then((detail) => {
                    setDetails((current) =>
                      new Map(current).set(target.original, detail)
                    )
                    target.toggleExpanded(true)
                  }, handleServerError)
                  .finally(() => setLoadingId(undefined))
              })
            }
          />
        ),
      },
      ...metrics
        .flatMap(metricColumns)
        .map(({ id, metric, value }): ColumnDef<AnalysisRow> => ({
          id,
          accessorFn: value,
          sortingFn: 'basic',
          sortUndefined: 'last',
          sortDescFirst: metric.better !== 'lower',
          cell: ({ row }) => {
            const data = row.original
            const number = value(data)
            const concurrency =
              metric.key === 'peak' || metric.key === 'average'
            const title =
              concurrency && number !== undefined
                ? `${t('Timed attempts')}: ${formatNumber(data.timed_attempts, locale)}`
                : formatNumber(number, locale)
            return (
              <span title={title}>{formatMetric(metric, number, locale)}</span>
            )
          },
        })),
    ],
    [compare, loadDetails, loadingId, locale, metrics, showNames, t]
  )
  const defaultExpanded =
    (props.rows.length === 1 && !props.rows[0].has_children) ||
    props.expandGroups
      ? true
      : {}
  // eslint-disable-next-line react-hooks/incompatible-library -- TanStack Table v8 uses mutable table state.
  const table = useReactTable({
    data: tableRows,
    columns,
    state: { rowSelection, expanded: expanded ?? defaultExpanded },
    onExpandedChange: (update) =>
      setExpanded((current) =>
        functionalUpdate(update, current ?? defaultExpanded)
      ),
    onRowSelectionChange: (update) => {
      const next = functionalUpdate(update, rowSelection)
      setRowSelection(next)
      if (Object.keys(next).length === 0) setCompare(false)
    },
    getRowId: (item, _, parent) =>
      JSON.stringify([parent?.id, item.channel_id ?? item.name]),
    getSubRows: (item) => item.children,
    getRowCanExpand: (row) =>
      row.original.children
        ? row.original.children.length > 0
        : Boolean(row.original.has_children && props.loadDetails),
    getCoreRowModel: getCoreRowModel(),
    getExpandedRowModel: getExpandedRowModel(),
    getSortedRowModel: getSortedRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
    autoResetExpanded: false,
    autoResetPageIndex: false,
    enableSubRowSelection: false,
    enableMultiSort: false,
    initialState: {
      pagination: { pageIndex: 0, pageSize: 30 },
      sorting: [{ id: 'total', desc: true }],
    },
  })
  const selected = table.getSelectedRowModel().flatRows
  const comparing = compare && selected.length > 0
  const page = table.getRowModel().rows
  const parent = page[0]?.getParentRow()
  const groupedRows = parent ? [parent, ...page] : page
  const rows = comparing ? [...selected] : groupedRows
  // In comparison mode sort across parents, not inside each original group.
  const sort = table.getState().sorting[0]
  if (comparing && sort) {
    const fn = table.getColumn(sort.id)?.getSortingFn()
    if (fn) {
      rows.sort((a, b) => {
        const missingA = a.getValue(sort.id) === undefined
        const missingB = b.getValue(sort.id) === undefined
        if (missingA || missingB) return Number(missingA) - Number(missingB)
        return fn(a, b, sort.id) * (sort.desc ? -1 : 1)
      })
    }
  }
  const marks = useMemo(() => {
    if (!highlight) return
    const group = comparing ? selected.map((item) => item.original) : tableRows
    return metricHighlights(group, metrics, comparing)
  }, [highlight, metrics, comparing, selected, tableRows])
  return (
    <>
      <div className='flex shrink-0 flex-wrap items-center justify-between gap-3'>
        {props.filters}
        <div
          className='flex flex-wrap items-center gap-x-4 gap-y-2 text-xs'
          hidden={Boolean(props.placeholder)}
        >
          <label className='flex cursor-pointer items-center gap-1.5'>
            <Switch checked={highlight} onCheckedChange={setHighlight} />
            {t('Highlight differences')}
          </label>
          <label className='flex cursor-pointer items-center gap-1.5'>
            <Switch checked={showNames} onCheckedChange={setShowNames} />
            {t('Show channel names')}
          </label>
          {selected.length > 0 && (
            <div className='flex items-center gap-1'>
              <Button
                variant={comparing ? 'secondary' : 'ghost'}
                size='sm'
                aria-pressed={comparing}
                onClick={() => setCompare(!comparing)}
              >
                {t('Compare')} ({selected.length})
              </Button>
              <Button
                variant='ghost'
                size='icon-sm'
                aria-label={t('Clear selection')}
                title={t('Clear selection')}
                onClick={() => {
                  table.resetRowSelection()
                }}
              >
                <Eraser />
              </Button>
            </div>
          )}
          <MetricOptions table={table} metrics={metrics} />
        </div>
      </div>
      {props.note}
      {!props.rows.length &&
        (props.placeholder ?? <EmptyState title={t('No matching results')} />)}
      {props.rows.length > 0 && (
        <>
          <div
            key={comparing ? 'compare' : table.getState().pagination.pageIndex}
            className='min-h-52 flex-1 overflow-auto rounded-[7px] border'
          >
            <Table
              withContainer={false}
              aria-label={t('Channel analysis')}
              className='border-separate border-spacing-0 [&_td]:border-r [&_td]:border-b [&_td]:text-[13px] [&_td]:font-normal [&_th]:text-[13px] [&_thead_tr:nth-child(2)_th]:text-xs'
            >
              <AnalysisHeader
                table={table}
                metrics={metrics}
                view={props.view}
              />
              <TableBody className='[&>tr]:h-10'>
                {rows.map((row) => {
                  const highlights = marks?.get(row.original)
                  return (
                    <DataTableRow
                      key={row.id}
                      row={row}
                      className='data-[state=selected]:bg-info/15'
                      getColumnClassName={(id) =>
                        cn(
                          'min-w-20 px-2.5 py-1.5 text-center',
                          id === 'name' &&
                            'bg-background group-data-[state=selected]:bg-sidebar-accent sticky left-0 z-10 w-px text-left group-data-[state=selected]:shadow-[inset_3px_0_var(--info)]',
                          id === 'failure' &&
                            row.original.failure > 0 &&
                            'text-destructive',
                          id === 'interrupted' &&
                            row.original.interrupted > 0 &&
                            'text-warning',
                          highlights?.[id] === 'best' && 'bg-success/12',
                          highlights?.[id] === 'worst' && 'bg-destructive/10'
                        )
                      }
                    />
                  )
                })}
              </TableBody>
            </Table>
          </div>
          {!comparing && (
            <DataTablePagination table={table} compact={isMobile} />
          )}
        </>
      )}
    </>
  )
}
