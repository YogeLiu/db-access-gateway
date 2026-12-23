import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { api } from '../api'
import { Masking } from './Masking'
import type { Audit, Grant, Resource, User } from '../types'
import type { AuditPagination } from '../useAudits'
import type { Tab } from '../components/AppShell'
import {
  EmptyState,
  MetricCard,
  Modal,
  ModalActions,
  Notice,
  Pagination,
  SearchField,
  SectionHeader,
  Status,
  TableEmpty,
} from '../components/ui'
import { formatConstraint, formatDate } from '../lib/format'

const localPageSize = 8

type ResourceEntry = {
  resource_key: string
  display_name: string
  database_name: string
}

type ResourceDraft = {
  host: string
  port: number
  username: string
  password: string
  tls_mode: string
  max_rows: number
  max_write_rows: number
  statement_timeout_ms: number
  enabled: boolean
  version: number
  databases: ResourceEntry[]
}

type GrantDraft = {
  principal_id: string
  resource_id: string
  action: Grant['action']
  require_reason: boolean
  row_limit: number | null
  statement_timeout_ms: number | null
}

const newResourceDraft = (): ResourceDraft => ({
  host: '',
  port: 3306,
  username: '',
  password: '',
  tls_mode: 'required',
  max_rows: 1000,
  max_write_rows: 100,
  statement_timeout_ms: 10000,
  enabled: false,
  version: 0,
  databases: [{ resource_key: '', display_name: '', database_name: '' }],
})

const newGrantDraft = (): GrantDraft => ({
  principal_id: '',
  resource_id: '',
  action: 'query_read',
  require_reason: false,
  row_limit: 200,
  statement_timeout_ms: 5000,
})

function useClientPagination<T>(
  items: T[],
  query: string,
  matches: (item: T, normalizedQuery: string) => boolean,
) {
  const [page, setPage] = useState(1)
  const filtered = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase()
    return normalizedQuery ? items.filter((item) => matches(item, normalizedQuery)) : items
  }, [items, matches, query])
  const totalPages = Math.max(Math.ceil(filtered.length / localPageSize), 1)
  const rows = filtered.slice((page - 1) * localPageSize, page * localPageSize)

  useEffect(() => setPage(1), [query])
  useEffect(() => {
    if (page > totalPages) setPage(totalPages)
  }, [page, totalPages])

  return { page, setPage, rows, total: filtered.length, totalPages }
}

function ListToolbar({
  query,
  onQueryChange,
  placeholder,
  count,
}: {
  query: string
  onQueryChange: (value: string) => void
  placeholder: string
  count: number
}) {
  return (
    <div className="listToolbar">
      <SearchField value={query} onChange={onQueryChange} placeholder={placeholder} />
      <span className="resultCount">{count} 项</span>
    </div>
  )
}

export function AdminWorkspace({
  users,
  resources,
  grants,
  audits,
  auditMeta,
  refresh,
  fail,
  notify,
  activeTab,
  onTabChange,
  onAuditPageChange,
}: {
  users: User[]
  resources: Resource[]
  grants: Grant[]
  audits: Audit[]
  auditMeta: AuditPagination
  refresh: (throwOnError?: boolean) => Promise<void>
  fail: (message: string) => void
  notify: (message: string) => void
  activeTab: Tab
  onTabChange: (tab: Tab) => void
  onAuditPageChange: (direction: 'previous' | 'next') => void
}) {
  if (activeTab === 'masking') return <Masking resources={resources} />
  if (activeTab === 'users') return <Users users={users} refresh={refresh} fail={fail} notify={notify} />
  if (activeTab === 'resources') return <Resources resources={resources} refresh={refresh} fail={fail} notify={notify} />
  if (activeTab === 'grants') return <Grants users={users} resources={resources} grants={grants} refresh={refresh} fail={fail} />
  if (activeTab === 'audits') return <Audits audits={audits} meta={auditMeta} onPageChange={onAuditPageChange} />
  return <Overview users={users} resources={resources} grants={grants} audits={audits} onTabChange={onTabChange} />
}

function Overview({
  users,
  resources,
  grants,
  audits,
  onTabChange,
}: {
  users: User[]
  resources: Resource[]
  grants: Grant[]
  audits: Audit[]
  onTabChange: (tab: Tab) => void
}) {
  const denied = audits.filter((audit) => ['DENIED', 'REJECTED', 'FAILED'].includes(audit.outcome)).length
  const quickLinks: { tab: Tab; title: string; detail: string; icon: string }[] = [
    { tab: 'users', title: '管理用户账号', detail: '注册成员、停用账号或重置密码', icon: '◎' },
    { tab: 'resources', title: '登记数据库资源', detail: '配置目标、TLS 和查询限制', icon: '▦' },
    { tab: 'grants', title: '配置授权策略', detail: '按账号和资源授予最小权限', icon: '◇' },
  ]

  return (
    <div className="pageStack">
      <section className="metricsGrid">
        <MetricCard label="活跃账号" value={users.filter((user) => user.status === 'active').length} detail={`${users.length} 个已登记账号`} />
        <MetricCard label="可用资源" value={resources.filter((resource) => resource.enabled).length} detail={`${resources.length} 个数据库资源`} />
        <MetricCard label="生效授权" value={grants.length} detail="没有匹配时默认拒绝" />
        <MetricCard label="最近拒绝" value={denied} detail="当前审计页中的拒绝 / 失败" tone={denied ? 'danger' : 'default'} />
      </section>

      <section className="panel quickPanel">
        <SectionHeader kicker="快速入口" title="常用操作" detail="管理账号、数据库资源和访问权限。" />
        <div className="quickLinks">
          {quickLinks.map((item) => (
            <button className="quickLink" type="button" key={item.tab} onClick={() => onTabChange(item.tab)}>
              <span className="quickLinkIcon" aria-hidden="true">{item.icon}</span>
              <span><strong>{item.title}</strong><small>{item.detail}</small></span>
              <b aria-hidden="true">↗</b>
            </button>
          ))}
        </div>
      </section>

      <section className="panel">
        <SectionHeader
          kicker="最近请求"
          title="审计活动"
          detail="查看最近请求的 SQL 和执行结果。"
          action={<button className="button buttonSecondary" type="button" onClick={() => onTabChange('audits')}>查看全部</button>}
        />
        {audits.length ? <AuditTable audits={audits.slice(0, 6)} /> : <EmptyState title="暂无审计记录" detail="当 MCP 请求产生后，最终状态会显示在这里。" />}
      </section>
    </div>
  )
}

function Users({ users, refresh, fail, notify }: { users: User[]; refresh: () => Promise<void>; fail: (message: string) => void; notify: (message: string) => void }) {
  const [query, setQuery] = useState('')
  const [modal, setModal] = useState<'create' | 'edit' | 'reset' | null>(null)
  const [selected, setSelected] = useState<User | null>(null)
  const [form, setForm] = useState({ username: '', display_name: '', password: '' })
  const [resetPassword, setResetPassword] = useState('')
  const [editForm, setEditForm] = useState({ username: '', display_name: '', status: 'active' as User['status'] })
  const [editError, setEditError] = useState('')
  const [saving, setSaving] = useState(false)
  const paged = useClientPagination(users, query, (user, normalizedQuery) =>
    [user.username, user.display_name, user.role, user.status].some((value) => value.toLowerCase().includes(normalizedQuery)),
  )

  async function create(event: FormEvent) {
    event.preventDefault()
    try {
      await api('/api/v1/admin/users', { method: 'POST', body: JSON.stringify(form) })
      setModal(null)
      setForm({ username: '', display_name: '', password: '' })
      await refresh()
    } catch (error) {
      fail((error as Error).message)
    }
  }

  function openEdit(user: User) {
    setSelected(user)
    setEditForm({ username: user.username, display_name: user.display_name, status: user.status })
    setEditError('')
    setModal('edit')
  }

  async function edit(event: FormEvent) {
    event.preventDefault()
    if (!selected || saving) return
    if (selected.status === 'active' && editForm.status === 'disabled' && !window.confirm(`确定停用账号 ${selected.username} 吗？该账号将无法继续建立访问会话。`)) return
    setSaving(true)
    setEditError('')
    try {
      await api(`/api/v1/admin/users/${selected.id}`, { method: 'PATCH', body: JSON.stringify(editForm) })
      setModal(null)
      await refresh()
      notify('用户账号已更新')
    } catch (error) {
      setEditError((error as Error).message)
    } finally {
      setSaving(false)
    }
  }

  async function reset(event: FormEvent) {
    event.preventDefault()
    if (!selected) return
    try {
      await api(`/api/v1/admin/users/${selected.id}`, { method: 'PATCH', body: JSON.stringify({ password: resetPassword }) })
      setModal(null)
      setResetPassword('')
      await refresh()
    } catch (error) {
      fail((error as Error).message)
    }
  }

  async function toggle(user: User) {
    if (user.status === 'active' && !window.confirm(`确定停用账号 ${user.username} 吗？该账号将无法继续建立访问会话。`)) return
    try {
      await api(`/api/v1/admin/users/${user.id}`, { method: 'PATCH', body: JSON.stringify({ status: user.status === 'active' ? 'disabled' : 'active' }) })
      await refresh()
    } catch (error) {
      fail((error as Error).message)
    }
  }

  return (
    <div className="pageStack">
      <section className="panel">
        <SectionHeader
          kicker="身份目录"
          title="用户账号"
          detail="管理员负责账号生命周期；用户自行管理自己的 Access Token。"
          action={<button className="button buttonPrimary" type="button" onClick={() => setModal('create')}>＋ 注册用户</button>}
        />
        <ListToolbar query={query} onQueryChange={setQuery} placeholder="搜索账号、显示名称或状态" count={paged.total} />
        <div className="tableScroll">
          <table>
            <caption className="visuallyHidden">用户账号列表</caption>
            <thead><tr><th>账号</th><th>角色</th><th>密码</th><th>状态</th><th>创建时间</th><th>操作</th></tr></thead>
            <tbody>
              {paged.rows.length ? paged.rows.map((user) => (
                <tr key={user.id}>
                  <td><strong>{user.username}</strong><small>{user.display_name || '未设置显示名称'}</small></td>
                  <td><span className="tag">{user.role === 'admin' ? '管理员' : '用户'}</span></td>
                  <td>{user.password_set ? <span className="status statusGood"><i aria-hidden="true" />已设置</span> : <span className="status statusBad"><i aria-hidden="true" />待设置</span>}</td>
                  <td><Status value={user.status} /></td>
                  <td>{formatDate(user.created_at)}</td>
                  <td><div className="rowActions"><button className="tableButton" type="button" onClick={() => openEdit(user)}>编辑</button><button className="tableButton" type="button" onClick={() => { setSelected(user); setResetPassword(''); setModal('reset') }}>重置密码</button><button className="tableButton" type="button" onClick={() => void toggle(user)}>{user.status === 'active' ? '停用' : '启用'}</button></div></td>
                </tr>
              )) : <TableEmpty colSpan={6} title={query ? '没有匹配的账号' : '还没有用户账号'} />}
            </tbody>
          </table>
        </div>
        <Pagination page={paged.page} totalPages={paged.totalPages} total={paged.total} onChange={paged.setPage} />
      </section>

      {modal === 'create' && (
        <Modal title="注册用户" onClose={() => setModal(null)}>
          <form className="form" onSubmit={create}>
            <label htmlFor="create-username">账号<input id="create-username" name="username" value={form.username} onChange={(event) => setForm({ ...form, username: event.target.value })} autoComplete="off" autoFocus required placeholder="zhangsan" /></label>
            <label htmlFor="create-display-name">显示名称<input id="create-display-name" name="display_name" value={form.display_name} onChange={(event) => setForm({ ...form, display_name: event.target.value })} autoComplete="off" placeholder="业务开发" /></label>
            <label htmlFor="create-password">初始密码<input id="create-password" name="new_password" type="password" value={form.password} onChange={(event) => setForm({ ...form, password: event.target.value })} autoComplete="new-password" minLength={8} required placeholder="至少 8 个字符" /></label>
            <ModalActions onCancel={() => setModal(null)} submit="创建账号" />
          </form>
        </Modal>
      )}
      {modal === 'edit' && selected && (
        <Modal title={`编辑 ${selected.username} 的账号`} onClose={() => { if (!saving) setModal(null) }}>
          <form className="form" onSubmit={edit}>
            <label htmlFor="edit-username">账号<input id="edit-username" name="username" value={editForm.username} onChange={(event) => setEditForm({ ...editForm, username: event.target.value })} autoComplete="off" autoFocus required maxLength={80} readOnly={selected.role === 'admin'} disabled={saving} /></label>
            <p className="formHint">{selected.role === 'admin' ? '管理员登录账号固定，可修改显示名称和状态。' : '修改账号后请使用新账号登录，已有授权和 Access Token 继续保留。'}</p>
            <label htmlFor="edit-display-name">显示名称<input id="edit-display-name" name="display_name" value={editForm.display_name} onChange={(event) => setEditForm({ ...editForm, display_name: event.target.value })} autoComplete="off" maxLength={120} disabled={saving} /></label>
            <label htmlFor="edit-status">状态<select id="edit-status" name="status" value={editForm.status} onChange={(event) => setEditForm({ ...editForm, status: event.target.value as User['status'] })} disabled={saving}><option value="active">启用</option><option value="disabled">停用</option></select></label>
            {editError && <Notice kind="error">{editError}</Notice>}
            <div className="modalActions"><button className="button buttonSecondary" type="button" onClick={() => setModal(null)} disabled={saving}>取消</button><button className="button buttonPrimary" type="submit" disabled={saving}>{saving ? '保存中…' : '保存修改'}</button></div>
          </form>
        </Modal>
      )}
      {modal === 'reset' && selected && (
        <Modal title={`重置 ${selected.username} 的密码`} onClose={() => setModal(null)}>
          <form className="form" onSubmit={reset}>
            <p className="formHint">重置后该用户的现有网页登录会话将失效。</p>
            <label htmlFor="reset-password">新密码<input id="reset-password" name="new_password" type="password" value={resetPassword} onChange={(event) => setResetPassword(event.target.value)} autoComplete="new-password" autoFocus minLength={8} required /></label>
            <ModalActions onCancel={() => setModal(null)} submit="确认重置" />
          </form>
        </Modal>
      )}
    </div>
  )
}

function Resources({
  resources,
  refresh,
  fail,
  notify,
}: {
  resources: Resource[]
  refresh: () => Promise<void>
  fail: (message: string) => void
  notify: (message: string) => void
}) {
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [draft, setDraft] = useState<ResourceDraft>(newResourceDraft())
  const paged = useClientPagination(resources, query, (resource, normalizedQuery) =>
    [resource.resource_key, resource.display_name, resource.host, resource.database_name, resource.username].some((value) => value.toLowerCase().includes(normalizedQuery)),
  )

  async function save(event: FormEvent) {
    event.preventDefault()
    const database = draft.databases[0]
    const common = {
      host: draft.host,
      port: draft.port,
      username: draft.username,
      password: draft.password,
      tls_mode: draft.tls_mode,
      max_rows: draft.max_rows,
      max_write_rows: draft.max_write_rows,
      statement_timeout_ms: draft.statement_timeout_ms,
      enabled: draft.enabled,
    }
    try {
      if (editingId) {
        await api(`/api/v1/admin/resources/${editingId}`, {
          method: 'PATCH',
          body: JSON.stringify({ ...common, ...database, version: draft.version }),
        })
      } else {
        await api('/api/v1/admin/resources/batch', {
          method: 'POST',
          body: JSON.stringify({ ...common, resources: draft.databases }),
        })
        notify(`已创建 ${draft.databases.length} 个数据库资源`)
      }
      closeEditor()
      await refresh()
    } catch (error) {
      fail((error as Error).message)
    }
  }

  async function test(resource: Resource) {
    try {
      await api(`/api/v1/admin/resources/${resource.id}/test`, { method: 'POST', body: '{}' })
      notify(`${resource.resource_key} 连接测试通过`)
    } catch (error) {
      fail((error as Error).message)
    }
  }

  function closeEditor() {
    setOpen(false)
    setEditingId(null)
    setDraft(newResourceDraft())
  }

  function edit(resource: Resource) {
    setEditingId(resource.id)
    setDraft({
      host: resource.host,
      port: resource.port,
      username: resource.username,
      password: '',
      tls_mode: resource.tls_mode,
      max_rows: resource.max_rows,
      max_write_rows: resource.max_write_rows,
      statement_timeout_ms: resource.statement_timeout_ms,
      enabled: resource.enabled,
      version: resource.version,
      databases: [{ resource_key: resource.resource_key, display_name: resource.display_name, database_name: resource.database_name }],
    })
    setOpen(true)
  }

  function updateDatabaseRow(index: number, field: keyof ResourceEntry, value: string) {
    setDraft((previous) => ({
      ...previous,
      databases: previous.databases.map((item, itemIndex) => itemIndex === index ? { ...item, [field]: value } : item),
    }))
  }

  function addDatabaseRow() {
    setDraft((previous) => ({
      ...previous,
      databases: [...previous.databases, { resource_key: '', display_name: '', database_name: '' }],
    }))
  }

  function removeDatabaseRow(index: number) {
    setDraft((previous) => ({
      ...previous,
      databases: previous.databases.length > 1 ? previous.databases.filter((_, itemIndex) => itemIndex !== index) : previous.databases,
    }))
  }

  return (
    <div className="pageStack">
      <section className="panel">
        <SectionHeader
          kicker="数据源"
          title="数据库资源"
          detail="数据库密码直接填写，由网关加密保存；用户只能看到自己被授予的资源和动作。"
          action={<button className="button buttonPrimary" type="button" onClick={() => { setDraft(newResourceDraft()); setEditingId(null); setOpen(true) }}>＋ 添加资源</button>}
        />
        <ListToolbar query={query} onQueryChange={setQuery} placeholder="搜索资源键、主机或数据库名" count={paged.total} />
        <div className="tableScroll">
          <table>
            <caption className="visuallyHidden">数据库资源列表</caption>
		    <thead><tr><th>资源</th><th>目标</th><th>连接账号</th><th>限制</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              {paged.rows.length ? paged.rows.map((resource) => (
                <tr key={resource.id}>
                  <td><strong>{resource.display_name || resource.resource_key}</strong><small><code>{resource.resource_key}</code></small></td>
                  <td><code>{resource.host}:{resource.port}</code><small>{resource.database_name}</small></td>
                  <td><strong>{resource.username}</strong><small>TLS：{resource.tls_mode} · 密码{resource.password_set ? '已加密' : '未设置'}</small></td>
                  <td>{resource.max_rows} 行<small>{resource.statement_timeout_ms} ms</small></td>
                  <td><Status value={resource.enabled ? 'enabled' : 'disabled'} /></td>
                  <td><div className="rowActions"><button className="tableButton" type="button" onClick={() => edit(resource)}>编辑</button><button className="tableButton" type="button" onClick={() => void test(resource)}>测试连接</button></div></td>
                </tr>
              )) : <TableEmpty colSpan={6} title={query ? '没有匹配的资源' : '还没有登记数据库资源'} />}
            </tbody>
          </table>
        </div>
        <Pagination page={paged.page} totalPages={paged.totalPages} total={paged.total} onChange={paged.setPage} />
      </section>

      {open && (
        <Modal title={editingId ? '编辑数据库资源' : '登记数据库资源'} onClose={closeEditor} wide>
          <form className="form compactForm" onSubmit={save}>
            <section className="formSection">
              <div className="sectionHeader"><div><span className="sectionKicker">数据库</span><h3>{editingId ? '数据库资源' : '同一实例下的数据库'}</h3></div></div>
              {!editingId && <p className="formHint">以下连接信息由所有数据库共享；每一行会创建一个独立的资源和授权对象。</p>}
              {draft.databases.map((item, index) => (
                <div className="fieldGrid databaseEntry" key={index}>
                  <label htmlFor={`resource-key-${index}`}>资源键<input id={`resource-key-${index}`} name={`resource_key_${index}`} value={item.resource_key} disabled={Boolean(editingId)} onChange={(event) => updateDatabaseRow(index, 'resource_key', event.target.value)} autoComplete="off" required placeholder="orders_prod" /></label>
                  <label htmlFor={`resource-display-name-${index}`}>显示名称<input id={`resource-display-name-${index}`} name={`display_name_${index}`} value={item.display_name} onChange={(event) => updateDatabaseRow(index, 'display_name', event.target.value)} autoComplete="off" placeholder="Orders" /></label>
                  <div className="databaseRow">
                    <label htmlFor={`resource-database-${index}`}>Database<input id={`resource-database-${index}`} name={`database_name_${index}`} value={item.database_name} onChange={(event) => updateDatabaseRow(index, 'database_name', event.target.value)} autoComplete="off" required placeholder="orders" /></label>
                    {!editingId && <div className="databaseRowActions">
                      {index === 0 && <button className="databaseActionButton databaseActionAdd" type="button" onClick={addDatabaseRow} aria-label="添加数据库">＋</button>}
                      {index > 0 && <button className="databaseActionButton databaseActionRemove" type="button" onClick={() => removeDatabaseRow(index)} aria-label="移除数据库">−</button>}
                    </div>}
                  </div>
                </div>
              ))}
            </section>
            <div className="fieldGrid">
              <label htmlFor="resource-host">Host<input id="resource-host" name="host" value={draft.host} onChange={(event) => setDraft({ ...draft, host: event.target.value })} autoComplete="off" required placeholder="127.0.0.1" /></label>
              <label htmlFor="resource-port">Port<input id="resource-port" name="port" type="number" value={draft.port} onChange={(event) => setDraft({ ...draft, port: Number(event.target.value) })} required /></label>
            </div>
            <div className="fieldGrid">
              <label htmlFor="resource-username">连接账号<input id="resource-username" name="username" value={draft.username} onChange={(event) => setDraft({ ...draft, username: event.target.value })} autoComplete="off" required /></label>
              <label htmlFor="resource-password">数据库密码<input id="resource-password" name="password" type="password" value={draft.password} onChange={(event) => setDraft({ ...draft, password: event.target.value })} autoComplete="new-password" required={!editingId} placeholder={editingId ? '留空表示保持原密码' : '直接填写目标库密码'} /></label>
            </div>
            <div className="fieldGrid fieldGridThree">
              <label htmlFor="resource-tls">TLS<select id="resource-tls" name="tls_mode" value={draft.tls_mode} onChange={(event) => setDraft({ ...draft, tls_mode: event.target.value })}><option value="required">required</option><option value="preferred">preferred</option><option value="skip_verify">skip_verify</option><option value="disabled">disabled（不启用）</option></select></label>
              <label htmlFor="resource-timeout">超时 ms<input id="resource-timeout" name="statement_timeout_ms" type="number" value={draft.statement_timeout_ms} onChange={(event) => setDraft({ ...draft, statement_timeout_ms: Number(event.target.value) })} /></label>
              <label htmlFor="resource-max-rows">读取上限<input id="resource-max-rows" name="max_rows" type="number" value={draft.max_rows} onChange={(event) => setDraft({ ...draft, max_rows: Number(event.target.value) })} /></label>
            </div>
            <label htmlFor="resource-max-write-rows">写入行上限<input id="resource-max-write-rows" name="max_write_rows" type="number" value={draft.max_write_rows} onChange={(event) => setDraft({ ...draft, max_write_rows: Number(event.target.value) })} /></label>
            <label className="checkField" htmlFor="resource-enabled"><input id="resource-enabled" type="checkbox" checked={draft.enabled} onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />立即启用资源</label>
            <ModalActions onCancel={closeEditor} submit={editingId ? '保存修改' : '创建资源'} />
          </form>
        </Modal>
      )}
    </div>
  )
}

function Grants({ users, resources, grants, refresh, fail }: {
  users: User[]
  resources: Resource[]
  grants: Grant[]
  refresh: (throwOnError?: boolean) => Promise<void>
  fail: (message: string) => void
}) {
  const [principalId, setPrincipalId] = useState('')
  const [action, setAction] = useState<Grant['action']>('query_read')
  const [filter, setFilter] = useState<'all' | 'no' | 'yes'>('all')
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [operation, setOperation] = useState<'grant' | 'edit' | 'revoke' | null>(null)
  const [targets, setTargets] = useState<{ resource: Resource; grant?: Grant }[]>([])
  const [form, setForm] = useState<GrantDraft>(newGrantDraft())
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [message, setMessage] = useState('')
  const [stale, setStale] = useState(false)
  const [test, setTest] = useState<{ principal_id: string; resource_id: string; action: Grant['action'] }>({ principal_id: '', resource_id: '', action: 'query_read' })
  const [decision, setDecision] = useState<boolean | null>(null)
  const rows = resources.map((resource) => ({ resource, grant: grants.find((grant) => grant.principal_id === principalId && grant.resource_id === resource.id && grant.action === action) }))
  const authorizedCount = rows.filter((row) => row.grant).length
  const filtered = principalId ? rows.filter((row) => filter === 'all' || Boolean(row.grant) === (filter === 'yes')) : []
  const paged = useClientPagination(filtered, query, (row, normalized) => row.resource.resource_key.toLowerCase().includes(normalized))
  const chosen = rows.filter((row) => selected.includes(row.resource.id))
  const mixed = chosen.some((row) => row.grant) && chosen.some((row) => !row.grant)
  const visibleSelected = paged.rows.filter((row) => selected.includes(row.resource.id)).length
  const accountName = users.find((user) => user.id === principalId)?.username ?? principalId

  function clearSelection() {
    setSelected([])
    setMessage('')
    paged.setPage(1)
  }

  function openOperation(kind: 'grant' | 'edit' | 'revoke', items = chosen) {
    if (saving || stale || !principalId || !items.length) return
    if (items.some((item) => kind === 'grant' ? Boolean(item.grant) : !item.grant)) return
    setTargets(items)
    const grant = items[0].grant
    setForm({ ...newGrantDraft(), principal_id: principalId, action,
      ...(kind === 'edit' && grant ? { row_limit: grant.row_limit ?? null, statement_timeout_ms: grant.statement_timeout_ms ?? null, require_reason: grant.require_reason } : {}),
    })
    setSaveError('')
    setOperation(kind)
  }

  function closeEditor() {
    if (saving) return
    setOperation(null)
    setTargets([])
    setSaveError('')
  }

  async function reload() {
    setSaving(true)
    try {
      await refresh(true)
      setStale(false)
    } catch (error) {
      setStale(true)
      fail(`授权状态刷新失败，请重试刷新：${(error as Error).message}`)
    } finally {
      setSaving(false)
    }
  }

  async function save(event: FormEvent) {
    event.preventDefault()
    if (saving || stale || !operation || !targets.length) return
    setSaving(true)
    setSaveError('')
    const failed: typeof targets = []
    const errors: string[] = []
    for (const target of targets) {
      try {
        const body = { ...form, resource_id: target.resource.id }
        if (operation === 'grant') {
          await api('/api/v1/admin/grants', { method: 'POST', body: JSON.stringify(body) })
        } else if (operation === 'edit') {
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
      setTargets(failed)
      setSaveError(`${result}已保留失败项，可重试。${errors.join('；')}`)
    } else {
      setOperation(null)
      setTargets([])
    }
    try {
      await refresh(true)
      setStale(false)
    } catch (error) {
      setStale(true)
      fail(`操作已完成，但授权状态刷新失败。请重试刷新后再操作：${(error as Error).message}`)
    } finally {
      setSaving(false)
    }
  }

  async function authorize() {
    try {
      const result = await api<{ allowed: boolean }>('/api/v1/admin/authorize', { method: 'POST', body: JSON.stringify(test) })
      setDecision(result.allowed)
    } catch (error) {
      fail((error as Error).message)
    }
  }

  return (
    <div className="pageStack">
      <section className="panel">
        <SectionHeader kicker="访问策略" title="账号授权管理" detail="按账号和动作管理直接授权。高等级动作可能同时允许低等级访问，可在下方策略预演中确认。" />
        {stale && <div className="grantBatchBar" role="alert">授权状态尚未同步，已暂停变更。<button type="button" className="button buttonSecondary" disabled={saving} onClick={() => void reload()}>重试刷新</button></div>}
        <fieldset className="grantFormFields" disabled={saving || stale}>
          <div className="grantContext fieldGrid">
            <label htmlFor="grant-principal">账号<select id="grant-principal" value={principalId} onChange={(event) => { setPrincipalId(event.target.value); clearSelection() }}><option value="">选择账号</option>{users.filter((user) => user.role === 'user').map((user) => <option key={user.id} value={user.id}>{user.username}</option>)}</select></label>
            <label htmlFor="grant-action">动作<select id="grant-action" value={action} onChange={(event) => { setAction(event.target.value as Grant['action']); clearSelection() }}><option value="schema_read">查看结构 · schema_read</option><option value="query_read">只读查询 · query_read</option><option value="query_write">写入查询 · query_write</option></select></label>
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
      <section className="panel decisionPanel">
        <div>
          <span className="kicker">策略预演</span>
          <h2>判定一次访问</h2>
          <p>只计算授权，不连接业务数据库。适合在修改策略前确认 ALLOW / DENY。</p>
        </div>
        <div className="decisionForm">
          <select value={test.principal_id} onChange={(event) => setTest({ ...test, principal_id: event.target.value })} aria-label="选择账号"><option value="">选择账号</option>{users.map((user) => <option key={user.id} value={user.id}>{user.username}</option>)}</select>
          <select value={test.resource_id} onChange={(event) => setTest({ ...test, resource_id: event.target.value })} aria-label="选择资源"><option value="">选择资源</option>{resources.map((resource) => <option key={resource.id} value={resource.id}>{resource.resource_key}</option>)}</select>
          <select value={test.action} onChange={(event) => setTest({ ...test, action: event.target.value as Grant['action'] })} aria-label="选择动作"><option value="schema_read">schema_read</option><option value="query_read">query_read</option><option value="query_write">query_write</option></select>
          <button className="button buttonSecondary" type="button" onClick={() => void authorize()}>执行判定</button>
          {decision !== null && <strong className={`decisionResult ${decision ? 'decisionAllow' : 'decisionDeny'}`}>{decision ? 'ALLOW' : 'DENY'}</strong>}
        </div>
      </section>

      {operation && <Modal title={operation === 'revoke' ? '撤销授权' : operation === 'edit' ? '修改授权限制' : '授权资源'} onClose={closeEditor}>
        <form onSubmit={save} aria-busy={saving}>
          <p className="formHint">账号：{accountName} · 动作：{action} · {targets.length} 个资源</p>
          <ul className="grantTargets">{targets.map(({ resource, grant }) => <li key={resource.id}><strong>{resource.resource_key}</strong>{grant && <small>当前：{formatConstraint(grant.row_limit, grant.statement_timeout_ms, grant.require_reason)}</small>}</li>)}</ul>
          {operation === 'revoke' ? <p className="grantSaveError">确认后将删除上述资源的当前动作授权。其他动作的授权不受影响，账号仍可能通过其他授权访问。</p> : operation === 'edit' && <p className="formHint">以下参数将统一覆盖所列授权的当前限制。</p>}
          {stale && <p role="alert">授权状态刷新失败，请先<button type="button" className="tableButton" disabled={saving} onClick={() => void reload()}>重试刷新</button>再继续。</p>}
          <fieldset className="form grantFormFields" disabled={saving || stale}>
            {operation !== 'revoke' && <>
              <div className="fieldGrid"><label htmlFor="grant-row-limit">行数上限<input id="grant-row-limit" type="number" min="1" max="1000" step="1" placeholder="默认限制" value={form.row_limit ?? ''} onChange={(event) => setForm({ ...form, row_limit: event.target.value === '' ? null : Number(event.target.value) })} /></label><label htmlFor="grant-timeout">超时 ms<input id="grant-timeout" type="number" min="100" max="10000" step="1" placeholder="默认限制" value={form.statement_timeout_ms ?? ''} onChange={(event) => setForm({ ...form, statement_timeout_ms: event.target.value === '' ? null : Number(event.target.value) })} /></label></div>
              <label className="checkField" htmlFor="grant-reason"><input id="grant-reason" type="checkbox" checked={form.require_reason} onChange={(event) => setForm({ ...form, require_reason: event.target.checked })} />必须填写查询原因</label>
            </>}
            {saveError && <p className="grantSaveError" role="alert">{saveError}</p>}
            <div className="modalActions"><button type="button" className="button buttonSecondary" onClick={closeEditor}>取消</button><button type="submit" className={`button ${operation === 'revoke' ? 'grantRevokeButton' : 'buttonPrimary'}`}>{saving ? '处理中…' : operation === 'revoke' ? '确认撤销' : operation === 'edit' ? '保存修改' : '确认授权'}（{targets.length} 项）</button></div>
          </fieldset>
        </form>
      </Modal>}
    </div>
  )
}

function Audits({ audits, meta, onPageChange }: { audits: Audit[]; meta: AuditPagination; onPageChange: (direction: 'previous' | 'next') => void }) {
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('')
  const outcomes = useMemo(() => Array.from(new Set(audits.map((audit) => audit.outcome))), [audits])
  const rows = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase()
    return audits.filter((audit) => {
      const matchesStatus = !filter || audit.outcome === filter
      const matchesQuery = !normalizedQuery || [audit.username, audit.resource_key, audit.sql_text, audit.request_id, audit.error_code].filter(Boolean).some((value) => value!.toLowerCase().includes(normalizedQuery))
      return matchesStatus && matchesQuery
    })
  }, [audits, filter, query])

  return (
    <div className="pageStack">
      <section className="panel">
        <SectionHeader kicker="请求追踪" title="审计记录" detail="每条记录对应一次请求，展示 SQL 和最终执行结果。搜索和状态筛选仅作用于当前页。" />
        <div className="auditToolbar">
          <SearchField value={query} onChange={setQuery} placeholder="搜索账号、资源、SQL 或 Request ID" />
          <select className="compactSelect" value={filter} onChange={(event) => setFilter(event.target.value)} aria-label="按状态筛选"><option value="">全部状态</option>{outcomes.map((outcome) => <option key={outcome} value={outcome}>{outcome}</option>)}</select>
        </div>
        {meta.loading ? <EmptyState title="正在加载审计记录" /> : rows.length ? <AuditTable audits={rows} /> : <EmptyState title="没有匹配的审计记录" detail="可以尝试清空搜索或切换状态筛选。" />}
        <div className="pagination" aria-label="审计分页">
          <span>按最新记录翻页，不统计全历史总数</span>
          <div className="paginationControls">
            <button type="button" disabled={meta.loading || meta.page <= 1} onClick={() => onPageChange('previous')}>上一页</button>
            <strong>第 {meta.page} 页</strong>
            <button type="button" disabled={meta.loading || !meta.hasNext} onClick={() => onPageChange('next')}>下一页</button>
          </div>
        </div>
      </section>
    </div>
  )
}

export function AuditTable({ audits }: { audits: Audit[] }) {
  return (
    <div className="tableScroll">
      <table className="auditTable">
        <caption className="visuallyHidden">审计记录列表</caption>
        <thead><tr><th>时间</th><th>账号 / 资源</th><th>SQL</th><th>动作</th><th>结果</th><th>行数</th><th>敏感列</th><th>耗时</th><th>Request ID</th></tr></thead>
        <tbody>{audits.map((audit) => (
          <tr key={audit.id}>
            <td>{formatDate(audit.created_at)}</td>
            <td><strong>{audit.username || '—'}</strong><small>{audit.resource_key || '—'}</small></td>
            <td><code className="auditSql">{audit.sql_text || '—'}</code></td>
            <td><code>{audit.action || audit.tool}</code></td>
            <td><Status value={audit.outcome} />{audit.error_code && <small>{audit.error_code}</small>}</td>
            <td>{audit.row_count ?? '—'}<small>{audit.action === 'query_write' ? '影响行数' : '返回行数'}</small>{audit.truncated && <small>已截断：{audit.truncation_reason === 'row_limit' ? '行数上限' : '结果大小上限'}</small>}</td>
            <td><Sensitivity audit={audit} /></td>
            <td>{audit.duration_ms ?? '—'} ms</td>
            <td><code className="dim">{audit.request_id.slice(0, 8)}</code></td>
          </tr>
        ))}</tbody>
      </table>
    </div>
  )
}

const sensitivityUsage: Record<string, string> = { select: '输出', where: '条件', join: '关联', group_by: '分组', having: '分组条件', order_by: '排序', insert: '插入', update: '更新' }
function Sensitivity({ audit }: { audit: Audit }) {
  const refs = audit.sensitive_columns || []
  return <>
    {audit.sensitivity_status === 'unconfigured' ? '未配置敏感列' : audit.sensitivity_status !== 'complete' ? '无法判定' : refs.length ? '涉及敏感列' : '未命中已配置规则'}
    {refs.length > 0 && <details><summary>{refs.length} 项引用</summary>{refs.map((r, i) => <small key={i}><code>{r.table}.{r.column}</code> · {sensitivityUsage[r.usage] || r.usage} · {r.mode}</small>)}</details>}
  </>
}
