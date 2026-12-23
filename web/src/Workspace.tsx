import { useCallback, useEffect, useState } from 'react'
import { useAudits } from './useAudits'
import { api } from './api'
import { AppShell, type Tab } from './components/AppShell'
import { Notice } from './components/ui'
import { AdminWorkspace } from './features/admin'
import { Security, UserWorkspace } from './features/user'
import type { AccessResponse, APIToken, Grant, PrincipalAccess, Resource, TokenResponse, User } from './types'

type NoticeState = { kind: 'error' | 'success'; message: string } | null

const adminTabs: Tab[] = ['overview', 'users', 'resources', 'grants', 'audits', 'masking', 'security']
const userTabs: Tab[] = ['user-home', 'my-access', 'my-tokens', 'security']

function readTab(isAdmin: boolean): Tab {
  const candidate = window.location.hash.slice(1) as Tab
  const allowed = isAdmin ? adminTabs : userTabs
  return allowed.includes(candidate) ? candidate : allowed[0]
}

function useWorkspaceData(isAdmin: boolean) {
  const [loading, setLoading] = useState(false)
  const [notice, setNotice] = useState<NoticeState>(null)
  const [users, setUsers] = useState<User[]>([])
  const [resources, setResources] = useState<Resource[]>([])
  const [grants, setGrants] = useState<Grant[]>([])
  const [access, setAccess] = useState<PrincipalAccess[]>([])
  const [tokens, setTokens] = useState<APIToken[]>([])

  const refresh = useCallback(async (throwOnError = false) => {
    setLoading(true)
    setNotice(null)
    try {
      if (isAdmin) {
        const [userResponse, resourceResponse, grantResponse] = await Promise.all([
          api<User[]>('/api/v1/admin/users'),
          api<Resource[]>('/api/v1/admin/resources'),
          api<Grant[]>('/api/v1/admin/grants'),
        ])
        setUsers(userResponse)
        setResources(resourceResponse)
        setGrants(grantResponse)
      } else {
        const [accessResponse, tokenResponse] = await Promise.all([
          api<AccessResponse>('/api/v1/me/access'),
          api<TokenResponse>('/api/v1/me/tokens'),
        ])
        setAccess(accessResponse.items)
        setTokens(tokenResponse.items)
      }
    } catch (error) {
      setNotice({ kind: 'error', message: (error as Error).message })
      if (throwOnError) throw error
    } finally {
      setLoading(false)
    }
  }, [isAdmin])

  useEffect(() => {
    void refresh()
  }, [refresh])

  return {
    loading,
    notice,
    setNotice,
    refresh,
    users,
    resources,
    grants,
    access,
    tokens,
  }
}

export default function Workspace({ me, onLogout }: { me: User; onLogout: () => void }) {
  const isAdmin = me.role === 'admin'
  const [activeTab, setActiveTab] = useState<Tab>(() => readTab(isAdmin))
  const data = useWorkspaceData(isAdmin)
  const audit = useAudits(isAdmin && (activeTab === 'overview' || activeTab === 'audits'), activeTab === 'overview')

  useEffect(() => {
    const handleHashChange = () => setActiveTab(readTab(isAdmin))
    window.addEventListener('hashchange', handleHashChange)
    return () => window.removeEventListener('hashchange', handleHashChange)
  }, [isAdmin])

  function navigate(tab: Tab) {
    setActiveTab(tab)
    window.history.replaceState(null, '', `#${tab}`)
  }

  async function logout() {
    await api('/api/v1/auth/logout', { method: 'POST' }).catch(() => undefined)
    onLogout()
  }

  return (
    <AppShell
      me={me}
      activeTab={activeTab}
      onTabChange={navigate}
      onRefresh={() => { void data.refresh(); audit.refresh() }}
      onLogout={() => void logout()}
      loading={data.loading || audit.meta.loading}
    >
      {data.notice && <Notice kind={data.notice.kind} onDismiss={() => data.setNotice(null)}>{data.notice.message}</Notice>}
      {audit.error && <Notice kind="error">审计记录加载失败：{audit.error}</Notice>}
      {activeTab === 'security' ? <Security /> : isAdmin ? (
        <AdminWorkspace
          users={data.users}
          resources={data.resources}
          grants={data.grants}
          audits={audit.items}
          auditMeta={audit.meta}
          refresh={data.refresh}
          fail={(message) => data.setNotice({ kind: 'error', message })}
          notify={(message) => data.setNotice({ kind: 'success', message })}
          activeTab={activeTab}
          onTabChange={navigate}
          onAuditPageChange={audit.changePage}
        />
      ) : (
        <UserWorkspace
          activeTab={activeTab}
          me={me}
          access={data.access}
          tokens={data.tokens}
          refresh={data.refresh}
          fail={(message) => data.setNotice({ kind: 'error', message })}
          onTabChange={navigate}
        />
      )}
    </AppShell>
  )
}
