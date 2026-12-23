import { useMemo, useState, type FormEvent } from 'react'
import { api } from '../../api'
import { Field, ListToolbar, Modal, ModalActions, Pagination, SectionHeader, TableEmpty } from '../../components/ui'
import { formatConstraint } from '../../lib/format'
import { useClientPagination } from '../../lib/pagination'
import { actions } from '../../lib/policy'
import type { Action, Grant, Resource, User } from '../../types'
import { PolicyPreview } from './PolicyPreview'

type Row = { resource: Resource; grant?: Grant }
type Operation = { kind: 'grant' | 'edit' | 'revoke'; targets: Row[] }

type GrantDraft = {
  principal_id: string
  resource_id: string
  action: Action
  require_reason: boolean
  row_limit: number | null
  statement_timeout_ms: number | null
}

const newGrantDraft = (): GrantDraft => ({
  principal_id: '',
  resource_id: '',
  action: 'query_read',
  require_reason: false,
  row_limit: 200,
  statement_timeout_ms: 5000,
})

const operationText = {
  grant: { title: '授权资源', submit: '确认授权' },
  edit: { title: '修改授权限制', submit: '保存修改' },
  revoke: { title: '撤销授权', submit: '确认撤销' },
}

const matchesRow = (row: Row, query: string) => row.resource.resource_key.toLowerCase().includes(query)

export function Grants({ users, resources, grants, refresh, fail }: {
  users: User[]
  resources: Resource[]
  grants: Grant[]
  refresh: (throwOnError?: boolean) => Promise<void>
  fail: (message: string) => void
}) {
  const [principalId, setPrincipalId] = useState('')
  const [action, setAction] = useState<Action>('query_read')
  const [filter, setFilter] = useState<'all' | 'no' | 'yes'>('all')
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [operation, setOperation] = useState<Operation | null>(null)
  const [form, setForm] = useState<GrantDraft>(newGrantDraft())
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [message, setMessage] = useState('')
  const [stale, setStale] = useState(false)
  const rows = useMemo<Row[]>(() => {
    const granted = new Map(grants.filter((grant) => grant.principal_id === principalId && grant.action === action).map((grant) => [grant.resource_id, grant]))
    return resources.map((resource) => ({ resource, grant: granted.get(resource.id) }))
  }, [resources, grants, principalId, action])
  const authorizedCount = rows.filter((row) => row.grant).length
  const filtered = useMemo(
    () => principalId ? rows.filter((row) => filter === 'all' || Boolean(row.grant) === (filter === 'yes')) : [],
    [rows, principalId, filter],
  )
  const paged = useClientPagination(filtered, query, matchesRow)
  const chosen = rows.filter((row) => selected.includes(row.resource.id))
  const mixed = chosen.some((row) => row.grant) && chosen.some((row) => !row.grant)
  const visibleSelected = paged.rows.filter((row) => selected.includes(row.resource.id)).length
  const accountName = users.find((user) => user.id === principalId)?.username ?? principalId

  function clearSelection() {
    setSelected([])
    setMessage('')
    paged.setPage(1)
  }

  function openOperation(kind: Operation['kind'], items = chosen) {
    if (saving || stale || !principalId || !items.length) return
    if (items.some((item) => kind === 'grant' ? Boolean(item.grant) : !item.grant)) return
    const grant = items[0].grant
    setForm({ ...newGrantDraft(), principal_id: principalId, action,
      ...(kind === 'edit' && grant ? { row_limit: grant.row_limit ?? null, statement_timeout_ms: grant.statement_timeout_ms ?? null, require_reason: grant.require_reason } : {}),
    })
    setSaveError('')
    setOperation({ kind, targets: items })
  }

  function closeEditor() {
    if (saving) return
    setOperation(null)
    setSaveError('')
  }

  // While stale, changes stay blocked: they would act on outdated grants.
  async function syncGrants(failure: string) {
    setSaving(true)
    try {
      await refresh(true)
      setStale(false)
    } catch (error) {
      setStale(true)
      fail(`${failure}：${(error as Error).message}`)
    } finally {
      setSaving(false)
    }
  }

  const reload = () => syncGrants('授权状态刷新失败，请重试刷新')

  async function save(event: FormEvent) {
    event.preventDefault()
    if (saving || stale || !operation) return
    const { kind, targets } = operation
    setSaving(true)
    setSaveError('')
    const failed: Row[] = []
    const errors: string[] = []
    for (const target of targets) {
      try {
        const body = { ...form, resource_id: target.resource.id }
        if (kind === 'grant') {
          await api('/api/v1/admin/grants', { method: 'POST', body: JSON.stringify(body) })
        } else if (kind === 'edit') {
          await api(`/api/v1/admin/grants/${target.grant!.id}`, { method: 'PATCH', body: JSON.stringify(body) })
        } else {
          await api(`/api/v1/admin/grants/${target.grant!.id}`, { method: 'DELETE' })
        }
      } catch (error) {
        failed.push(target)
        errors.push(`${target.resource.resource_key}：${(error as Error).message}`)
      }
    }
    const result = `成功 ${targets.length - failed.length} 项，失败 ${failed.length} 项。`
    setMessage(result)
    setSelected(failed.map((target) => target.resource.id))
    if (failed.length) {
      setOperation({ kind, targets: failed })
      setSaveError(`${result}已保留失败项，可重试。${errors.join('；')}`)
    } else {
      setOperation(null)
    }
    await syncGrants('操作已完成，但授权状态刷新失败。请重试刷新后再操作')
  }

  return (
    <div className="pageStack">
      <section className="panel">
        <SectionHeader kicker="访问策略" title="账号授权管理" detail="按账号和动作管理直接授权。高等级动作可能同时允许低等级访问，可在下方策略预演中确认。" />
        {stale && <div className="grantBatchBar" role="alert">授权状态尚未同步，已暂停变更。<button type="button" className="button buttonSecondary" disabled={saving} onClick={() => void reload()}>重试刷新</button></div>}
        <fieldset className="grantFormFields" disabled={saving || stale}>
          <div className="grantContext fieldGrid">
            <label htmlFor="grant-principal">账号<select id="grant-principal" value={principalId} onChange={(event) => { setPrincipalId(event.target.value); clearSelection() }}><option value="">选择账号</option>{users.filter((user) => user.role === 'user').map((user) => <option key={user.id} value={user.id}>{user.username}</option>)}</select></label>
            <label htmlFor="grant-action">动作<select id="grant-action" value={action} onChange={(event) => { setAction(event.target.value as Action); clearSelection() }}>{actions.map(({ value, label }) => <option key={value} value={value}>{label} · {value}</option>)}</select></label>
          </div>
          <div className="grantTabs" aria-label="授权状态筛选">{([['all', '全部资源', resources.length], ['no', '未授权', resources.length - authorizedCount], ['yes', '已授权', authorizedCount]] as const).map(([key, label, count]) => <button key={key} type="button" className={filter === key ? 'active' : ''} aria-pressed={filter === key} disabled={!principalId} onClick={() => { setFilter(key); clearSelection() }}>{label}{principalId ? `（${count}）` : ''}</button>)}</div>
          <ListToolbar query={query} onQueryChange={(value) => { setQuery(value); paged.setPage(1) }} placeholder="搜索数据库资源" count={paged.total} />
          {selected.length > 0 && <div className="grantBatchBar"><span>已选择 {selected.length} 项</span><button type="button" className="tableButton" onClick={() => setSelected([])}>清空选择</button>{mixed ? <span>包含不同授权状态，请按“未授权”或“已授权”筛选后操作。</span> : chosen[0]?.grant ? <><button type="button" className="button buttonSecondary" onClick={() => openOperation('edit')}>批量修改限制</button><button type="button" className="button buttonSecondary tableButtonDanger" onClick={() => openOperation('revoke')}>撤销所选授权</button></> : <button type="button" className="button buttonPrimary" onClick={() => openOperation('grant')}>授权所选资源</button>}</div>}
          <div className="tableScroll"><table>
            <caption className="visuallyHidden">当前账号和动作的直接授权</caption>
            <thead><tr><th><input type="checkbox" aria-label="选择当前页资源" disabled={!paged.rows.length} checked={paged.rows.length > 0 && visibleSelected === paged.rows.length} ref={(input) => { if (input) input.indeterminate = visibleSelected > 0 && visibleSelected < paged.rows.length }} onChange={(event) => { const ids = paged.rows.map((row) => row.resource.id); setSelected(event.target.checked ? [...new Set([...selected, ...ids])] : selected.filter((id) => !ids.includes(id))) }} /></th><th>数据库资源</th><th>授权状态</th><th>当前限制</th><th>操作</th></tr></thead>
            <tbody>{paged.rows.length ? paged.rows.map((row) => <tr key={row.resource.id}>
              <td><input type="checkbox" aria-label={`选择 ${row.resource.resource_key}`} checked={selected.includes(row.resource.id)} onChange={(event) => setSelected(event.target.checked ? [...selected, row.resource.id] : selected.filter((id) => id !== row.resource.id))} /></td>
              <td><code>{row.resource.resource_key}</code></td><td><span className={`grantStatus ${row.grant ? 'grantStatusYes' : ''}`}>{row.grant ? '已授权' : '未授权'}</span></td>
              <td>{row.grant ? formatConstraint(row.grant.row_limit, row.grant.statement_timeout_ms, row.grant.require_reason) : '—'}</td>
              <td><div className="rowActions">{row.grant ? <><button type="button" className="tableButton" onClick={() => openOperation('edit', [row])}>修改</button><button type="button" className="tableButton tableButtonDanger" onClick={() => openOperation('revoke', [row])}>撤销</button></> : <button type="button" className="tableButton" onClick={() => openOperation('grant', [row])}>授权</button>}</div></td>
            </tr>) : <TableEmpty colSpan={5} title={!principalId ? '请先选择账号查看授权' : '没有匹配的资源'} />}</tbody>
          </table></div>
          <Pagination page={paged.page} totalPages={paged.totalPages} total={paged.total} onChange={paged.setPage} />
        </fieldset>
        {message && <p className="formHint" role="status">{message}</p>}
      </section>
      <PolicyPreview users={users} resources={resources} fail={fail} />

      {operation && <Modal title={operationText[operation.kind].title} onClose={closeEditor}>
        <form onSubmit={save} aria-busy={saving}>
          <p className="formHint">账号：{accountName} · 动作：{action} · {operation.targets.length} 个资源</p>
          <ul className="grantTargets">{operation.targets.map(({ resource, grant }) => <li key={resource.id}><strong>{resource.resource_key}</strong>{grant && <small>当前：{formatConstraint(grant.row_limit, grant.statement_timeout_ms, grant.require_reason)}</small>}</li>)}</ul>
          {operation.kind === 'revoke' ? <p className="grantSaveError">确认后将删除上述资源的当前动作授权。其他动作的授权不受影响，账号仍可能通过其他授权访问。</p> : operation.kind === 'edit' && <p className="formHint">以下参数将统一覆盖所列授权的当前限制。</p>}
          {stale && <p role="alert">授权状态刷新失败，请先<button type="button" className="tableButton" disabled={saving} onClick={() => void reload()}>重试刷新</button>再继续。</p>}
          <fieldset className="form grantFormFields" disabled={saving || stale}>
            {operation.kind !== 'revoke' && <>
              <div className="fieldGrid"><Field id="grant-row-limit" label="行数上限" type="number" min="1" max="1000" step="1" placeholder="默认限制" value={form.row_limit ?? ''} onChange={(value) => setForm({ ...form, row_limit: value === '' ? null : Number(value) })} /><Field id="grant-timeout" label="超时 ms" type="number" min="100" max="10000" step="1" placeholder="默认限制" value={form.statement_timeout_ms ?? ''} onChange={(value) => setForm({ ...form, statement_timeout_ms: value === '' ? null : Number(value) })} /></div>
              <label className="checkField" htmlFor="grant-reason"><input id="grant-reason" type="checkbox" checked={form.require_reason} onChange={(event) => setForm({ ...form, require_reason: event.target.checked })} />必须填写查询原因</label>
            </>}
            {saveError && <p className="grantSaveError" role="alert">{saveError}</p>}
            <ModalActions onCancel={closeEditor} submit={`${operationText[operation.kind].submit}（${operation.targets.length} 项）`} busy={saving} busyLabel={`处理中…（${operation.targets.length} 项）`} danger={operation.kind === 'revoke'} />
          </fieldset>
        </form>
      </Modal>}
    </div>
  )
}
