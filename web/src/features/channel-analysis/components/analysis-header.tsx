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
import type { Column, Table } from '@tanstack/react-table'
import { ArrowDown, ArrowUp, CircleHelp, SlidersHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { TableHead, TableHeader, TableRow } from '@/components/ui/table'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import type { AnalysisRow, AnalysisView } from '../api'
import { metricColumns, type Metric } from '../lib/metrics'

type HeaderProps = {
  table: Table<AnalysisRow>
  metrics: Metric[]
}

export function MetricOptions(props: HeaderProps) {
  const { t } = useTranslation()
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger render={<Button variant='outline' size='sm' />}>
        <SlidersHorizontal data-icon='inline-start' />
        {t('Columns')}
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align='end'
        className='max-h-[min(26rem,70dvh)] overflow-y-auto'
      >
        <DropdownMenuGroup>
          {props.metrics.map((metric) => {
            const group = metricColumns(metric)
            const visible = props.table.getColumn(group[0].id)?.getIsVisible()
            return (
              <DropdownMenuCheckboxItem
                key={metric.key}
                checked={visible}
                closeOnClick={false}
                disabled={
                  visible &&
                  props.table.getVisibleLeafColumns().length ===
                    group.length + 1
                }
                onCheckedChange={(checked) => {
                  props.table.setColumnVisibility((prev) => ({
                    ...prev,
                    ...Object.fromEntries(group.map(({ id }) => [id, checked])),
                  }))
                  if (
                    !checked &&
                    group.some(({ id }) =>
                      props.table.getColumn(id)?.getIsSorted()
                    )
                  ) {
                    props.table.setSorting([])
                  }
                }}
              >
                {metric.label}
              </DropdownMenuCheckboxItem>
            )
          })}
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function MetricHelp(props: { text: string }) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            size='icon-xs'
            variant='ghost'
            className='text-muted-foreground'
            aria-label={props.text}
          />
        }
      >
        <CircleHelp />
      </TooltipTrigger>
      <TooltipContent className='max-w-64'>{props.text}</TooltipContent>
    </Tooltip>
  )
}

function SortableHead(props: {
  column?: Column<AnalysisRow>
  metric: Metric
  percentile: string
  rowSpan?: number
}) {
  const sort = props.column?.getIsSorted()
  const direction = sort === 'asc' ? 'ascending' : 'descending'
  const label = props.percentile || props.metric.label
  return (
    <TableHead
      scope='col'
      rowSpan={props.rowSpan}
      aria-sort={sort ? direction : undefined}
      className={cn(
        'h-10 px-1 text-center font-semibold',
        props.percentile && 'text-muted-foreground h-8 font-normal'
      )}
    >
      <div className='flex items-center justify-center'>
        <Button
          size='xs'
          variant='ghost'
          aria-label={[props.metric.label, props.percentile].join(' ').trim()}
          onClick={props.column?.getToggleSortingHandler()}
          className={cn(
            'px-1',
            props.percentile
              ? 'text-[11px] font-normal'
              : 'text-[13px] font-semibold',
            sort && 'text-foreground'
          )}
        >
          {label}
          {sort === 'asc' && <ArrowUp data-icon='inline-end' />}
          {sort === 'desc' && <ArrowDown data-icon='inline-end' />}
        </Button>
        {!props.percentile && props.metric.help && (
          <MetricHelp text={props.metric.help} />
        )}
      </div>
    </TableHead>
  )
}

export function AnalysisHeader(props: HeaderProps & { view: AnalysisView }) {
  const { t } = useTranslation()
  const labels = [t('Channel'), t('Model')]
  const groups = props.metrics
    .map(metricColumns)
    .filter((group) => props.table.getColumn(group[0].id)?.getIsVisible())
  const percentiles = groups.filter((group) => group[0].percentile).flat()
  const span = percentiles.length ? 2 : 1
  return (
    <TableHeader className='sticky top-0 z-20 bg-(--table-header) [&_th]:border-r [&_th]:border-b'>
      <TableRow>
        <TableHead
          rowSpan={span}
          scope='col'
          className='sticky left-0 z-10 bg-(--table-header) px-3 font-semibold'
        >
          {(props.view === 'channel' ? labels : labels.reverse()).join(' / ')}
        </TableHead>
        {groups.map(([first]) => {
          const { metric } = first
          if (!metric.distributed) {
            return (
              <SortableHead
                key={first.id}
                column={props.table.getColumn(first.id)}
                metric={metric}
                percentile=''
                rowSpan={span}
              />
            )
          }
          return (
            <TableHead
              key={metric.key}
              colSpan={3}
              scope='colgroup'
              className='font-semibold'
            >
              <div className='flex items-center justify-center'>
                {metric.label}
                {metric.help && <MetricHelp text={metric.help} />}
              </div>
            </TableHead>
          )
        })}
      </TableRow>
      {percentiles.length > 0 && (
        <TableRow>
          {percentiles.map(({ id, metric, percentile }) => (
            <SortableHead
              key={id}
              column={props.table.getColumn(id)}
              metric={metric}
              percentile={percentile}
            />
          ))}
        </TableRow>
      )}
    </TableHeader>
  )
}
