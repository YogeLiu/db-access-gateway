import { useState, type FormEvent } from 'react'
import { api, attempt } from '../../api'
import { Field, ListToolbar, Modal, ModalActions, Pagination, SectionHeader, Status, TableEmpty } from '../../components/ui'
import { matchesText, useClientPagination } from '../../lib/pagination'
import type { Resource } from '../../types'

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

const newEntry = (): ResourceEntry => ({ resource_key: '', display_name: '', database_name: '' })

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
  databases: [newEntry()],
})

const matchesResource = (resource: Resource, query: string) =>
  matchesText([resource.resource_key, resource.display_name, resource.host, resource.database_name, resource.username], query)

export function Resources({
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
  const paged = useClientPagination(resources, query, matchesResource)

  async function save(event: FormEvent) {
    event.preventDefault()
    const { databases, version, ...common } = draft
    await attempt(async () => {
      if (editingId) {
        await api(`/api/v1/admin/resources/${editingId}`, {
          method: 'PATCH',
          body: JSON.stringify({ ...common, ...databases[0], version }),
        })
      } else {
        await api('/api/v1/admin/resources/batch', {
          method: 'POST',
          body: JSON.stringify({ ...common, resources: databases }),
        })
        notify(`已创建 ${databases.length} 个数据库资源`)
      }
      closeEditor()
      await refresh()
    }, fail)
  }

  async function test(resource: Resource) {
    await attempt(async () => {
      await api(`/api/v1/admin/resources/${resource.id}/test`, { method: 'POST', body: '{}' })
      notify(`${resource.resource_key} 连接测试通过`)
    }, fail)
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
      databases: [...previous.databases, newEntry()],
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
                  <Field id={`resource-key-${index}`} label="资源键" name={`resource_key_${index}`} value={item.resource_key} disabled={Boolean(editingId)} onChange={(value) => updateDatabaseRow(index, 'resource_key', value)} autoComplete="off" required placeholder="orders_prod" />
                  <Field id={`resource-display-name-${index}`} label="显示名称" name={`display_name_${index}`} value={item.display_name} onChange={(value) => updateDatabaseRow(index, 'display_name', value)} autoComplete="off" placeholder="Orders" />
                  <div className="databaseRow">
                    <Field id={`resource-database-${index}`} label="Database" name={`database_name_${index}`} value={item.database_name} onChange={(value) => updateDatabaseRow(index, 'database_name', value)} autoComplete="off" required placeholder="orders" />
                    {!editingId && <div className="databaseRowActions">
                      {index === 0 && <button className="databaseActionButton databaseActionAdd" type="button" onClick={addDatabaseRow} aria-label="添加数据库">＋</button>}
                      {index > 0 && <button className="databaseActionButton databaseActionRemove" type="button" onClick={() => removeDatabaseRow(index)} aria-label="移除数据库">−</button>}
                    </div>}
                  </div>
                </div>
              ))}
            </section>
            <div className="fieldGrid">
              <Field id="resource-host" label="Host" name="host" value={draft.host} onChange={(value) => setDraft({ ...draft, host: value })} autoComplete="off" required placeholder="127.0.0.1" />
              <Field id="resource-port" label="Port" name="port" type="number" value={draft.port} onChange={(value) => setDraft({ ...draft, port: Number(value) })} required />
            </div>
            <div className="fieldGrid">
              <Field id="resource-username" label="连接账号" name="username" value={draft.username} onChange={(value) => setDraft({ ...draft, username: value })} autoComplete="off" required />
              <Field id="resource-password" label="数据库密码" name="password" type="password" value={draft.password} onChange={(value) => setDraft({ ...draft, password: value })} autoComplete="new-password" required={!editingId} placeholder={editingId ? '留空表示保持原密码' : '直接填写目标库密码'} />
            </div>
            <div className="fieldGrid fieldGridThree">
              <label htmlFor="resource-tls">TLS<select id="resource-tls" name="tls_mode" value={draft.tls_mode} onChange={(event) => setDraft({ ...draft, tls_mode: event.target.value })}><option value="required">required</option><option value="preferred">preferred</option><option value="skip_verify">skip_verify</option><option value="disabled">disabled（不启用）</option></select></label>
              <Field id="resource-timeout" label="超时 ms" name="statement_timeout_ms" type="number" value={draft.statement_timeout_ms} onChange={(value) => setDraft({ ...draft, statement_timeout_ms: Number(value) })} />
              <Field id="resource-max-rows" label="读取上限" name="max_rows" type="number" value={draft.max_rows} onChange={(value) => setDraft({ ...draft, max_rows: Number(value) })} />
            </div>
            <Field id="resource-max-write-rows" label="写入行上限" name="max_write_rows" type="number" value={draft.max_write_rows} onChange={(value) => setDraft({ ...draft, max_write_rows: Number(value) })} />
            <label className="checkField" htmlFor="resource-enabled"><input id="resource-enabled" type="checkbox" checked={draft.enabled} onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })} />立即启用资源</label>
            <ModalActions onCancel={closeEditor} submit={editingId ? '保存修改' : '创建资源'} />
          </form>
        </Modal>
      )}
    </div>
  )
}
