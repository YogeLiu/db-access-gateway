import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, startRequest } from '../api'
import { Modal, Notice } from '../components/ui'
import { maskFormatOf, maskFormats, maskModes, previewMask } from '../lib/masking'

export type MaskField = { table_name: string; column_name: string; data_type: string; table_type: string }
export type MaskRule = { table_name: string; column_name: string; mode: string; keep_prefix?: number; keep_suffix?: number }

type ContentPreview = { masked_sample: string; matches: { name: number; phone: number; id_card: number; bank_card: number }; fully_hidden: boolean; reason: string }
const hiddenReasons: Record<string, string> = {
  invalid_json: 'JSON 格式不完整或不合法', duplicate_key: 'JSON 包含重复字段',
  depth_limit: '嵌套超过 16 层', size_limit: '内容超过 256 KiB',
  invalid_utf8: '内容不是有效的 UTF-8 文本',
}

const maxSampleBytes = 256 * 1024

// Mount one editor per field: closing it discards the sample and aborts a preview.
export function MaskRuleEditor({ resourceId, field, rule, onClose, onSaved }: {
  resourceId: string
  field: MaskField
  rule?: MaskRule
  onClose: () => void
  onSaved: () => void
}) {
  const [mode, setMode] = useState(rule?.mode ?? 'plain')
  const [prefix, setPrefix] = useState(rule?.keep_prefix ?? 3)
  const [suffix, setSuffix] = useState(rule?.keep_suffix ?? 4)
  const [format, setFormat] = useState(maskFormatOf(prefix, suffix))
  const [sample, setSample] = useState(rule?.mode === 'content' ? '' : '13812345678')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [contentPreview, setContentPreview] = useState<ContentPreview | null>(null)
  const [previewError, setPreviewError] = useState('')
  const [previewLoading, setPreviewLoading] = useState(false)
  const abortPreview = useRef(() => {})
  useEffect(() => () => abortPreview.current(), [])

  function clearPreview() {
    abortPreview.current()
    setContentPreview(null); setPreviewError(''); setPreviewLoading(false)
  }

  function previewContent() {
    clearPreview()
    if (new TextEncoder().encode(sample).length > maxSampleBytes) {
      setPreviewError('预览文本不能超过 256 KiB，请缩短后重试。')
      return
    }
    setPreviewLoading(true)
    abortPreview.current = startRequest((signal) => api<ContentPreview>(`/api/v1/admin/resources/${resourceId}/masking/preview`, {
      method: 'POST', signal, body: JSON.stringify({ mode: 'content', sample }),
    }), { data: setContentPreview, error: setPreviewError, settled: () => setPreviewLoading(false) })
  }

  function selectFormat(id: string) {
    setFormat(id)
    const preset = maskFormats.find((item) => item.id === id)
    if (preset) { setPrefix(preset.prefix); setSuffix(preset.suffix) }
  }

  async function save(event: FormEvent) {
    event.preventDefault()
    if (saving) return
    setSaving(true); setError('')
    try {
      const keep = mode === 'content' ? {} : { keep_prefix: prefix, keep_suffix: suffix }
      await api(`/api/v1/admin/resources/${resourceId}/masking`, {
        method: 'PUT', body: JSON.stringify({ table_name: field.table_name, column_name: field.column_name, mode, ...keep }),
      })
      onSaved()
    } catch (cause) {
      setError((cause as Error).message)
      setSaving(false)
    }
  }

  return <Modal title={field.table_name + '.' + field.column_name} onClose={() => { if (!saving) onClose() }}>
    <form className="form" onSubmit={save}>
      <label>显示方式<select value={mode} onChange={e => { clearPreview(); setMode(e.target.value) }}>{Object.entries(maskModes).map(([v, label]) => <option value={v} key={v}>{label}</option>)}</select></label>
      {mode === 'partial' && <>
        <label>常用格式<select value={format} onChange={e => selectFormat(e.target.value)}>{maskFormats.map(({ id, label }) => <option key={id} value={id}>{label}</option>)}<option value="custom">自定义（修改下方位数）</option></select></label>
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
        <p className="formHint">脱敏结果：{previewMask(sample, mode, prefix, suffix)}</p>
      </>}
      {error && <Notice kind="error">{error}</Notice>}<button className="button buttonPrimary" disabled={saving}>{saving ? '保存中…' : '保存规则'}</button>
    </form>
  </Modal>
}
