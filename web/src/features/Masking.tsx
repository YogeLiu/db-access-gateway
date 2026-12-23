import { useEffect, useState } from 'react'
import { api, startRequest } from '../api'
import { Notice, Pagination, SearchField, SectionHeader } from '../components/ui'
import { maskModes } from '../lib/masking'
import { matchesText, useClientPagination } from '../lib/pagination'
import type { Resource } from '../types'
import { MaskRuleEditor, type MaskField, type MaskRule } from './MaskRuleEditor'

const matchesField = (field: MaskField, query: string) => matchesText([`${field.table_name}.${field.column_name}`], query)

export function Masking({ resources }: { resources: Resource[] }) {
  const [resourceId, setResourceId] = useState('')
  const [tables, setTables] = useState<string[]>([])
  const [table, setTable] = useState('')
  const [tableQuery, setTableQuery] = useState('')
  const [tablesLoading, setTablesLoading] = useState(false)
  const [fields, setFields] = useState<MaskField[]>([])
  const [rules, setRules] = useState<MaskRule[]>([])
  const [query, setQuery] = useState('')
  const [revision, setRevision] = useState(0)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState<MaskField | null>(null)
  const paged = useClientPagination(fields, query, matchesField, 20)
  const { setPage } = paged

  useEffect(() => {
    setTables([]); setTable(''); setTablesLoading(false)
    if (!resourceId) return
    setTablesLoading(true); setError('')
    return startRequest((signal) => api<string[]>(`/api/v1/admin/resources/${resourceId}/tables`, { signal }), {
      data: setTables, error: setError, settled: () => setTablesLoading(false),
    })
  }, [resourceId])

  // Load both together: fields without their rules would all look like plaintext.
  useEffect(() => {
    setFields([]); setRules([]); setError(''); setPage(1); setLoading(false)
    if (!resourceId || !table) return
    setLoading(true)
    return startRequest((signal) => Promise.all([
      api<MaskField[]>(`/api/v1/admin/resources/${resourceId}/fields?table=${encodeURIComponent(table)}`, { signal }),
      api<MaskRule[]>(`/api/v1/admin/resources/${resourceId}/masking`, { signal }),
    ]), {
      data: ([loadedFields, loadedRules]) => { setFields(loadedFields.filter((field) => field.table_type === 'BASE TABLE')); setRules(loadedRules) },
      error: setError,
      settled: () => setLoading(false),
    })
  }, [resourceId, table, revision, setPage])

  const findRule = (field: MaskField) => rules.find((rule) => rule.table_name === field.table_name && rule.column_name === field.column_name)

  return <section className="panel">
    <SectionHeader kicker="" title="敏感字段脱敏" detail="按数据库资源、表和字段配置，对该资源的所有 MCP 用户生效。未配置的字段默认明文。" />
    <div className="auditToolbar maskingToolbar">
      <label>数据库资源<select value={resourceId} onChange={e => { setResourceId(e.target.value); setTable(''); setFields([]); setTableQuery('') }}><option value="">请选择数据库</option>{resources.map(r => <option key={r.id} value={r.id}>{r.resource_key} / {r.database_name}</option>)}</select></label>
      {resourceId && <><SearchField value={tableQuery} onChange={setTableQuery} placeholder="搜索数据表" /><label>数据表<select value={table} disabled={tablesLoading} onChange={e => { setTable(e.target.value); setFields([]); setQuery('') }}><option value="">{tablesLoading ? '加载数据表中…' : '请选择数据表'}</option>{tables.filter(t => t === table || t.toLowerCase().includes(tableQuery.toLowerCase())).map(t => <option key={t} value={t}>{t}</option>)}</select></label></>}
    </div>
    <p className="formHint">半脱敏可设置保留前后位数：手机号可保留前 3 后 4 位（138****5678），身份证前 4 后 4 位，银行卡前 6 后 4 位。姓名可选择按字数脱敏：两字保留第二字，三字及以上保留首尾。单字姓名或半脱敏长度不足时全隐藏，NULL 保持 NULL。</p>
    <p className="formHint">脱敏仅影响返回结果，筛选和排序仍使用原始值；该资源只允许读取基础表，不支持写入、视图和自定义函数。</p>
    {error && <Notice kind="error">{error}</Notice>}
    {!table ? <p className="formHint">请选择数据库和数据表，再查看字段。</p> : <>
      <SearchField value={query} onChange={setQuery} placeholder="搜索当前表字段" />
      {loading ? <p role="status">加载字段中…</p> : <div className="tableScroll"><table><thead><tr><th>字段</th><th>类型</th><th>显示方式</th><th>操作</th></tr></thead><tbody>{paged.rows.map(f => {
        const rule = findRule(f)
        return <tr key={f.column_name}><td>{f.column_name}</td><td>{f.data_type}</td><td>{maskModes[rule?.mode ?? 'plain']}{rule?.mode === 'partial' && <small>保留前 {rule.keep_prefix ?? 1} / 后 {rule.keep_suffix ?? 1} 位</small>}{rule?.mode === 'name' && <small>两字留第二字，三字及以上留首尾</small>}{rule?.mode === 'content' && <small>处理报文中可识别的姓名、手机号、身份证和银行卡</small>}</td><td><button className="tableButton" onClick={() => setEditing(f)}>设置脱敏</button></td></tr>
      })}{!paged.rows.length && <tr><td colSpan={4}>没有匹配的字段。</td></tr>}</tbody></table></div>}
      <Pagination page={paged.page} totalPages={paged.totalPages} total={paged.total} onChange={paged.setPage} />
    </>}
    {editing && <MaskRuleEditor
      key={`${editing.table_name}.${editing.column_name}`}
      resourceId={resourceId}
      field={editing}
      rule={findRule(editing)}
      onClose={() => setEditing(null)}
      onSaved={() => { setEditing(null); setRevision((value) => value + 1) }}
    />}
  </section>
}
