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
import type { AnalysisRow, AnalysisView } from '../api'

export function filterAnalysisRows(
  rows: AnalysisRow[],
  view: AnalysisView,
  successRateBelow?: number,
  ttftP95Above?: number
): AnalysisRow[] {
  if (successRateBelow === undefined && ttftP95Above === undefined) return rows

  function matches(row: AnalysisRow): boolean {
    if (
      successRateBelow !== undefined &&
      (row.success_rate === null || row.success_rate >= successRateBelow)
    ) {
      return false
    }
    const p95 = row.ttft_ms?.[1]
    return (
      ttftP95Above === undefined ||
      (p95 !== undefined && p95 / 1000 > ttftP95Above)
    )
  }

  if (view === 'channel') return rows.filter(matches)

  return rows.flatMap((row) => {
    const children = row.children?.filter(matches)
    // The percentiles of the remaining children cannot reconstruct the model totals.
    return children?.length ? [{ ...row, children }] : []
  })
}
