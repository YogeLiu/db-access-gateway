import type { Tab } from '../components/AppShell'
import type { Audit, Grant, Resource, User } from '../types'
import type { AuditPagination } from '../useAudits'
import { Audits } from './admin/Audits'
import { Grants } from './admin/Grants'
import { Overview } from './admin/Overview'
import { Resources } from './admin/Resources'
import { Users } from './admin/Users'
import { Masking } from './Masking'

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
