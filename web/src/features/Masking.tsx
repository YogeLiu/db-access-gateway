import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from '../api'
import type { Resource } from '../types'
import { Modal, Notice, Pagination, SearchField, SectionHeader } from '../components/ui'

type Field = { table_name: string; column_name: string; data_type: string; table_type: string }
type Rule = { table_name: string; column_name: string; mode: string; keep_prefix?: number; keep_suffix?: number }
const labels: Record<string, string> = { plain: '明文', partial: '半脱敏', name: '姓名（按字数）', content: '内容脱敏（JSON / 长文本）', full: '全脱敏' }

type ContentPreview = { masked_sample: string; matches: { name: number; phone: number; id_card: number; bank_card: number }; fully_hidden: boolean; reason: string }
const hiddenReasons: Record<string, string> = {
  invalid_json: 'JSON 格式不完整或不合法', duplicate_key: 'JSON 包含重复字段',
  depth_limit: '嵌套超过 16 层', size_limit: '内容超过 256 KiB',
  budget_limit: '处理内容超过限额', invalid_utf8: '内容不是有效的 UTF-8 文本',
}

export function Masking({ resources }: { resources: Resource[] }) {
  const [resourceId, setResourceId] = useState('')
  const [tables, setTables] = useState<string[]>([])
  const [table, setTable] = useState('')
  const [tableQuery, setTableQuery] = useState('')
  const [tablesLoading, setTablesLoading] = useState(false)
  const [prefix, setPrefix] = useState(3)
  const [suffix, setSuffix] = useState(4)
  const [format, setFormat] = useState('phone')
  const [sample, setSample] = useState('13812345678')
  const [fields, setFields] = useState<Field[]>([])
  const [rules, setRules] = useState<Rule[]>([])
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(1)
  const [revision, setRevision] = useState(0)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState<Field | null>(null)
  const [mode, setMode] = useState('plain')
  const [saving, setSaving] = useState(false)
  const [contentPreview, setContentPreview] = useState<ContentPreview | null>(null)
  const [previewError, setPreviewError] = useState('')
  const [previewLoading, setPreviewLoading] = useState(false)
  const previewRequest = useRef<AbortController | null>(null)
  useEffect(() => () => previewRequest.current?.abort(), [])
  function clearPreview() {
    previewRequest.current?.abort()
    previewRequest.current = null
    setContentPreview(null); setPreviewError(''); setPreviewLoading(false)
  }
  async function previewContent() {
    clearPreview()
    if (new TextEncoder().encode(sample).length > 256 * 1024) {
      setPreviewError('预览文本不能超过 256 KiB，请缩短后重试。')
      return
    }
    const controller = new AbortController()
    previewRequest.current = controller
    setPreviewLoading(true)
    try {
      const result = await api<ContentPreview>(`/api/v1/admin/resources/${resourceId}/masking/preview`, {
        method: 'POST', signal: controller.signal, body: JSON.stringify({ mode: 'content', sample }),
      })
      if (previewRequest.current === controller && !controller.signal.aborted) setContentPreview(result)
    } catch (e) {
      if (previewRequest.current === controller && !controller.signal.aborted) setPreviewError((e as Error).message)
    } finally {
      if (previewRequest.current === controller && !controller.signal.aborted) setPreviewLoading(false)
    }
  }
  const id = resourceId
  useEffect(() => {
    const controller = new AbortController()
    setTables([]); setTable(''); setTablesLoading(false)
    if (!id) return
    setTablesLoading(true); setError('')
    api<string[]>(`/api/v1/admin/resources/${id}/tables`, { signal: controller.signal })
      .then(t => { if (!controller.signal.aborted) setTables(t) })
      .catch(e => { if (!controller.signal.aborted) setError(e.message) })
      .finally(() => { if (!controller.signal.aborted) setTablesLoading(false) })
    return () => controller.abort()
  }, [id])
  useEffect(() => {
    const controller = new AbortController()
    setFields([]); setRules([]); setError(''); setPage(1)
    setLoading(false)
    if (!id || !table) return
    setLoading(true)
    Promise.all([
      api<Field[]>(`/api/v1/admin/resources/${id}/fields?table=${encodeURIComponent(table)}`, { signal: controller.signal }),
      api<Rule[]>(`/api/v1/admin/resources/${id}/masking`, { signal: controller.signal }),
    ]).then(([f, r]) => { if (!controller.signal.aborted) { setFields(f.filter(x => x.table_type === 'BASE TABLE')); setRules(r) } })
      .catch(e => { if (!controller.signal.aborted) setError(e.message) })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [id, table, revision])
  const getMode = (f: Field) => rules.find(r => r.table_name === f.table_name && r.column_name === f.column_name)?.mode || 'plain'
  const rows = fields.filter(f => (f.table_name + '.' + f.column_name).toLowerCase().includes(query.toLowerCase()))
  async function save(e: FormEvent) {
    e.preventDefault()
    if (!editing || saving) return
    setSaving(true); setError('')
    try {
      await api(`/api/v1/admin/resources/${id}/masking`, { method: 'PUT', body: JSON.stringify({ table_name: editing.table_name, column_name: editing.column_name, mode, ...(mode === 'content' ? {} : { keep_prefix: prefix, keep_suffix: suffix }) }) })
      clearPreview(); setSample(''); setEditing(null); setRevision(v => v + 1)
    } catch (e) { setError((e as Error).message) } finally { setSaving(false) }
  }
  const chars = Array.from(sample)
  let preview = '******'
  if (mode === 'plain') {
    preview = sample
  } else if (mode === 'name' && chars.length === 2) {
    preview = '*' + chars[1]
  } else if (mode === 'name' && chars.length >= 3) {
    preview = chars[0] + '*' + chars[chars.length - 1]
  } else if (mode === 'partial' && chars.length > prefix + suffix) {
    preview = chars.slice(0, prefix).join('') + '****' + (suffix ? chars.slice(-suffix).join('') : '')
  }
  return <section className="panel">
    <SectionHeader kicker="" title="敏感字段脱敏" detail="按数据库资源、表和字段配置，对该资源的所有 MCP 用户生效。未配置的字段默认明文。" />
    <div className="auditToolbar maskingToolbar">
      <label>数据库资源<select value={id} disabled={saving} onChange={e => { clearPreview(); setSample(''); setResourceId(e.target.value); setTable(''); setFields([]); setTableQuery(''); setEditing(null) }}><option value="">请选择数据库</option>{resources.map(r => <option key={r.id} value={r.id}>{r.resource_key} / {r.database_name}</option>)}</select></label>
      {id && <><SearchField value={tableQuery} onChange={setTableQuery} placeholder="搜索数据表" /><label>数据表<select value={table} disabled={tablesLoading || saving} onChange={e => { clearPreview(); setSample(''); setTable(e.target.value); setFields([]); setQuery(''); setPage(1); setEditing(null) }}><option value="">{tablesLoading ? '加载数据表中…' : '请选择数据表'}</option>{tables.filter(t => t === table || t.toLowerCase().includes(tableQuery.toLowerCase())).map(t => <option key={t} value={t}>{t}</option>)}</select></label></>}
    </div>
    <p className="formHint">半脱敏可设置保留前后位数：手机号可保留前 3 后 4 位（138****5678），身份证前 4 后 4 位，银行卡前 6 后 4 位。姓名可选择按字数脱敏：两字保留第二字，三字及以上保留首尾。单字姓名或半脱敏长度不足时全隐藏，NULL 保持 NULL。</p>
    <p className="formHint">脱敏仅影响返回结果，筛选和排序仍使用原始值；该资源只允许读取基础表，不支持写入、视图和自定义函数。</p>
    {error && <Notice kind="error">{error}</Notice>}
    {!table ? <p className="formHint">请选择数据库和数据表，再查看字段。</p> : <>
      <SearchField value={query} onChange={v => { setQuery(v); setPage(1) }} placeholder="搜索当前表字段" />
      {loading ? <p role="status">加载字段中…</p> : <div className="tableScroll"><table><thead><tr><th>字段</th><th>类型</th><th>显示方式</th><th>操作</th></tr></thead><tbody>{rows.slice((page - 1) * 20, page * 20).map(f => {
        const rule = rules.find(r => r.table_name === f.table_name && r.column_name === f.column_name)
        return <tr key={f.column_name}><td>{f.column_name}</td><td>{f.data_type}</td><td>{labels[getMode(f)]}{rule?.mode === 'partial' && <small>保留前 {rule.keep_prefix ?? 1} / 后 {rule.keep_suffix ?? 1} 位</small>}{rule?.mode === 'name' && <small>两字留第二字，三字及以上留首尾</small>}{rule?.mode === 'content' && <small>处理报文中可识别的姓名、手机号、身份证和银行卡</small>}</td><td><button className="tableButton" onClick={() => { clearPreview(); const p = rule?.keep_prefix ?? 3; const s = rule?.keep_suffix ?? 4; setEditing(f); setMode(getMode(f)); setPrefix(p); setSuffix(s); setFormat(p === 3 && s === 4 ? 'phone' : p === 1 && s === 1 ? 'name' : p === 4 && s === 4 ? 'id' : 'custom'); setSample(getMode(f) === 'content' ? '' : '13812345678'); setError('') }}>设置脱敏</button></td></tr>
      })}{!rows.length && <tr><td colSpan={4}>没有匹配的字段。</td></tr>}</tbody></table></div>}
      <Pagination page={page} totalPages={Math.ceil(rows.length / 20)} total={rows.length} onChange={setPage} />
    </>}
    {editing && <Modal title={editing.table_name + '.' + editing.column_name} onClose={() => { if (!saving) { clearPreview(); setSample(''); setEditing(null) } }}><form className="form" onSubmit={save}>
      <label>显示方式<select value={mode} onChange={e => { clearPreview(); setMode(e.target.value) }}>{Object.entries(labels).map(([v, label]) => <option value={v} key={v}>{label}</option>)}</select></label>
      {mode === 'partial' && <>
        <label>常用格式<select value={format} onChange={e => { const selected = e.target.value; setFormat(selected); if (selected === 'phone') { setPrefix(3); setSuffix(4) } else if (selected === 'name') { setPrefix(1); setSuffix(1) } else if (selected === 'id') { setPrefix(4); setSuffix(4) } }}><option value="phone">手机号：前 3 后 4</option><option value="name">首尾：前 1 后 1</option><option value="id">身份证：前 4 后 4</option><option value="custom">自定义（修改下方位数）</option></select></label>
        <div className="fieldGrid"><label>保留前几位<input type="number" min={0} max={64} step={1} required value={prefix} onChange={e => { setPrefix(Number(e.target.value)); setFormat('custom') }} /></label><label>保留后几位<input type="number" min={0} max={64} step={1} required value={suffix} onChange={e => { setSuffix(Number(e.target.value)); setFormat('custom') }} /></label></div>
      </>}
      {mode === 'name' && <p className="formHint">两个字保留第二个字，三个字及以上保留第一个和最后一个字；隐藏部分固定显示一个 *。一个字或空文本全部隐藏。</p>}
      {mode === 'content' ? <>
        <p className="formHint">保护报文中可识别的姓名、手机号、身份证和银行卡：姓名两字留末字，多字留首尾；手机号前 3 后 4 位，身份证前 4 后 4 位，银行卡前 6 后 4 位。未知字段、无标签姓名或编码内容可能无法识别，严格保护请选择全脱敏。</p>
        <label>预览文本（不会保存）<textarea className="maskingSample" rows={6} value={sample} placeholder={'可粘贴合成样例，例如：{"insured_name":"张三","phone":"13800138000"}'} onChange={e => { clearPreview(); setSample(e.target.value) }} /></label>
        <p className="formHint">仅点击预览时发送样例，最多 256 KiB。JSON 可能重新排版，敏感数字会变成字符串；格式错误或超限时整段隐藏。</p>
        <button className="button" type="button" disabled={previewLoading} onClick={previewContent}>{previewLoading ? '预览中…' : '预览脱敏结果'}</button>
        {previewError && <Notice kind="error">{previewError}</Notice>}
        {contentPreview && <div aria-live="polite">
          {contentPreview.fully_hidden && <Notice kind="info">无法完整处理，已全部隐藏：{hiddenReasons[contentPreview.reason] || '内容处理受限'}。</Notice>}
          <p className="formHint">命中：姓名 {contentPreview.matches.name} 处，手机号 {contentPreview.matches.phone} 处，身份证 {contentPreview.matches.id_card} 处，银行卡 {contentPreview.matches.bank_card ?? 0} 处。</p>
          <pre className="maskingPreview">{contentPreview.masked_sample || '空文本，无需脱敏'}</pre>
        </div>}
      </> : <>
        <label>预览文本（不会保存）<input value={sample} onChange={e => { clearPreview(); setSample(e.target.value) }} /></label>
        <p className="formHint">脱敏结果：{preview}</p>
      </>}
      {error && <Notice kind="error">{error}</Notice>}<button className="button buttonPrimary" disabled={saving}>{saving ? '保存中…' : '保存规则'}</button>
    </form></Modal>}
  </section>
}
