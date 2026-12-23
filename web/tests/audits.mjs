import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const server = await createServer({ server: { middlewareMode: true, hmr: false, ws: false }, appType: 'custom' })
try {
  const { AdminWorkspace } = await server.ssrLoadModule('/src/features/admin.tsx')
  const { AuditTable } = await server.ssrLoadModule('/src/features/admin/Audits.tsx')
  const props = {
    activeTab: 'audits', users: [], resources: [], grants: [], audits: [],
    auditMeta: { page: 1, hasNext: true, loading: false },
    refresh: async () => {}, fail: () => {}, notify: () => {}, onTabChange: () => {}, onAuditPageChange: () => {},
  }
  const render = (auditMeta) => renderToStaticMarkup(createElement(AdminWorkspace, { ...props, auditMeta }))
  const first = render(props.auditMeta)
  assert.match(first, /disabled="">上一页/)
  assert.match(first, /<button type="button">下一页/)
  assert.match(first, /第 1 页/)
  assert.ok(!first.includes('共 0 项'), 'audit navigation must not depend on a full-history count')
  const last = render({ page: 5, hasNext: false, loading: false })
  assert.match(last, /<button type="button">上一页/)
  assert.match(last, /disabled="">下一页/)
  const loading = render({ page: 2, hasNext: true, loading: true })
  assert.match(loading, /正在加载审计记录/)
  assert.match(loading, /disabled="">上一页/)
  assert.match(loading, /disabled="">下一页/)
  const auditRows = renderToStaticMarkup(createElement(AuditTable, { audits: [
    { id: 1, request_id: 'r1', created_at: '2026-10-27T12:00:00+08:00', tool: 'query_sql', action: 'query_read', outcome: 'SUCCEEDED', row_count: 0, sensitivity_status: 'complete', sensitive_columns: [{ table: 'users', column: 'phone', usage: 'where', mode: 'partial' }], truncated: true, truncation_reason: 'result_bytes' },
    { id: 2, request_id: 'r2', created_at: '2026-10-27T12:00:00+08:00', tool: 'query_sql', action: 'query_write', outcome: 'COMMITTED', row_count: 3, sensitivity_status: 'unconfigured' },
    { id: 3, request_id: 'r3', created_at: '2026-10-27T12:00:00+08:00', tool: 'query_sql', outcome: 'FAILED' },
  ] }))
  for (const text of ['返回行数', '影响行数', 'users.phone', '条件', '无法判定', '未配置敏感列', '结果大小上限']) assert.ok(auditRows.includes(text), text)
  assert.match(auditRows, /<td>0<small>返回行数/)
  assert.match(auditRows, /<td>—<small>返回行数/)
  console.log('PASS: audit navigation, query row semantics, truncation and sensitivity')
} finally {
  await server.close()
}
