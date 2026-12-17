import { readFileSync } from 'node:fs'
import { parse } from 'yaml'
import type { DataSpec } from './scenarios.ts'

export interface Region {
  role: string
  name: string
}
export interface ApiDef {
  file: string
  wrap?: boolean
}
export interface PageDef {
  name: string
  route: string
  regions: Region[]
  data_regions: Region[]
  empty_state: { text: string }
  error_state: { role: string }
  data: Record<string, DataSpec[]>
}
export interface Contract {
  viewports: Record<string, { width: number; height: number }>
  apis: Record<string, ApiDef>
  axe_allow: { rule: string; reason: string }[]
  pages: PageDef[]
}

export function loadContract(path: string): Contract {
  return parse(readFileSync(path, 'utf8')) as Contract
}
