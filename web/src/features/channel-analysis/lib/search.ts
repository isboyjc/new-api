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
import z from 'zod'

const timestamp = z.number().int().positive().max(8640000000000).optional()

export const analysisSearchSchema = z.object({
  view: z.enum(['channel', 'model']).optional(),
  channel: z.number().int().positive().optional(),
  keyword: z.string().max(128).optional(),
  model: z.string().max(255).optional(),
  modelRule: z.literal([0, 1, 2, 3]).optional(),
  start: timestamp,
  end: timestamp,
  successRateBelow: z.number().min(0).max(100).optional().catch(undefined),
  ttftP95Above: z.number().nonnegative().optional().catch(undefined),
})
