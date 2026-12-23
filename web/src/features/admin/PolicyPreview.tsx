import { useState } from 'react'
import { api, attempt } from '../../api'
import { actions } from '../../lib/policy'
import type { Action, Resource, User } from '../../types'

export function PolicyPreview({ users, resources, fail }: { users: User[]; resources: Resource[]; fail: (message: string) => void }) {
  const [test, setTest] = useState<{ principal_id: string; resource_id: string; action: Action }>({ principal_id: '', resource_id: '', action: 'query_read' })
  const [decision, setDecision] = useState<boolean | null>(null)

  const authorize = () => attempt(async () => {
    const result = await api<{ allowed: boolean }>('/api/v1/admin/authorize', { method: 'POST', body: JSON.stringify(test) })
    setDecision(result.allowed)
  }, fail)

  return (
    <section className="panel decisionPanel">
      <div>
        <span className="kicker">策略预演</span>
        <h2>判定一次访问</h2>
        <p>只计算授权，不连接业务数据库。适合在修改策略前确认 ALLOW / DENY。</p>
      </div>
      <div className="decisionForm">
        <select value={test.principal_id} onChange={(event) => setTest({ ...test, principal_id: event.target.value })} aria-label="选择账号"><option value="">选择账号</option>{users.map((user) => <option key={user.id} value={user.id}>{user.username}</option>)}</select>
        <select value={test.resource_id} onChange={(event) => setTest({ ...test, resource_id: event.target.value })} aria-label="选择资源"><option value="">选择资源</option>{resources.map((resource) => <option key={resource.id} value={resource.id}>{resource.resource_key}</option>)}</select>
        <select value={test.action} onChange={(event) => setTest({ ...test, action: event.target.value as Action })} aria-label="选择动作">{actions.map(({ value }) => <option key={value} value={value}>{value}</option>)}</select>
        <button className="button buttonSecondary" type="button" onClick={() => void authorize()}>执行判定</button>
        {decision !== null && <strong className={`decisionResult ${decision ? 'decisionAllow' : 'decisionDeny'}`}>{decision ? 'ALLOW' : 'DENY'}</strong>}
      </div>
    </section>
  )
}
