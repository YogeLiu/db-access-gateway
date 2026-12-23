import { useState, type FormEvent } from 'react'
import { api, attempt } from '../../api'
import { Field, ListToolbar, Modal, ModalActions, Notice, Pagination, SectionHeader, Status, TableEmpty } from '../../components/ui'
import { formatDate } from '../../lib/format'
import { matchesText, useClientPagination } from '../../lib/pagination'
import type { User } from '../../types'

const matchesUser = (user: User, query: string) => matchesText([user.username, user.display_name, user.role, user.status], query)

const confirmDisable = (user: User) => window.confirm(`确定停用账号 ${user.username} 吗？该账号将无法继续建立访问会话。`)

export function Users({ users, refresh, fail, notify }: { users: User[]; refresh: () => Promise<void>; fail: (message: string) => void; notify: (message: string) => void }) {
  const [query, setQuery] = useState('')
  const [modal, setModal] = useState<'create' | 'edit' | 'reset' | null>(null)
  const [selected, setSelected] = useState<User | null>(null)
  const [form, setForm] = useState({ username: '', display_name: '', password: '' })
  const [resetPassword, setResetPassword] = useState('')
  const [editForm, setEditForm] = useState({ username: '', display_name: '', status: 'active' as User['status'] })
  const [editError, setEditError] = useState('')
  const [saving, setSaving] = useState(false)
  const paged = useClientPagination(users, query, matchesUser)

  async function create(event: FormEvent) {
    event.preventDefault()
    await attempt(async () => {
      await api('/api/v1/admin/users', { method: 'POST', body: JSON.stringify(form) })
      setModal(null)
      setForm({ username: '', display_name: '', password: '' })
      await refresh()
    }, fail)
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
    if (selected.status === 'active' && editForm.status === 'disabled' && !confirmDisable(selected)) return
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
    await attempt(async () => {
      await api(`/api/v1/admin/users/${selected.id}`, { method: 'PATCH', body: JSON.stringify({ password: resetPassword }) })
      setModal(null)
      setResetPassword('')
      await refresh()
    }, fail)
  }

  async function toggle(user: User) {
    if (user.status === 'active' && !confirmDisable(user)) return
    await attempt(async () => {
      await api(`/api/v1/admin/users/${user.id}`, { method: 'PATCH', body: JSON.stringify({ status: user.status === 'active' ? 'disabled' : 'active' }) })
      await refresh()
    }, fail)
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
            <Field id="create-username" label="账号" name="username" value={form.username} onChange={(value) => setForm({ ...form, username: value })} autoComplete="off" autoFocus required placeholder="zhangsan" />
            <Field id="create-display-name" label="显示名称" name="display_name" value={form.display_name} onChange={(value) => setForm({ ...form, display_name: value })} autoComplete="off" placeholder="业务开发" />
            <Field id="create-password" label="初始密码" name="new_password" type="password" value={form.password} onChange={(value) => setForm({ ...form, password: value })} autoComplete="new-password" minLength={8} required placeholder="至少 8 个字符" />
            <ModalActions onCancel={() => setModal(null)} submit="创建账号" />
          </form>
        </Modal>
      )}
      {modal === 'edit' && selected && (
        <Modal title={`编辑 ${selected.username} 的账号`} onClose={() => { if (!saving) setModal(null) }}>
          <form className="form" onSubmit={edit}>
            <Field id="edit-username" label="账号" name="username" value={editForm.username} onChange={(value) => setEditForm({ ...editForm, username: value })} autoComplete="off" autoFocus required maxLength={80} readOnly={selected.role === 'admin'} disabled={saving} />
            <p className="formHint">{selected.role === 'admin' ? '管理员登录账号固定，可修改显示名称和状态。' : '修改账号后请使用新账号登录，已有授权和 Access Token 继续保留。'}</p>
            <Field id="edit-display-name" label="显示名称" name="display_name" value={editForm.display_name} onChange={(value) => setEditForm({ ...editForm, display_name: value })} autoComplete="off" maxLength={120} disabled={saving} />
            <label htmlFor="edit-status">状态<select id="edit-status" name="status" value={editForm.status} onChange={(event) => setEditForm({ ...editForm, status: event.target.value as User['status'] })} disabled={saving}><option value="active">启用</option><option value="disabled">停用</option></select></label>
            {editError && <Notice kind="error">{editError}</Notice>}
            <ModalActions onCancel={() => setModal(null)} submit="保存修改" busy={saving} busyLabel="保存中…" />
          </form>
        </Modal>
      )}
      {modal === 'reset' && selected && (
        <Modal title={`重置 ${selected.username} 的密码`} onClose={() => setModal(null)}>
          <form className="form" onSubmit={reset}>
            <p className="formHint">重置后该用户的现有网页登录会话将失效。</p>
            <Field id="reset-password" label="新密码" name="new_password" type="password" value={resetPassword} onChange={(value) => setResetPassword(value)} autoComplete="new-password" autoFocus minLength={8} required />
            <ModalActions onCancel={() => setModal(null)} submit="确认重置" />
          </form>
        </Modal>
      )}
    </div>
  )
}
