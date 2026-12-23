import type { Tab } from '../../components/AppShell'
import { EmptyState, MetricCard, SectionHeader } from '../../components/ui'
import { deniedOutcomes } from '../../lib/policy'
import type { Audit, Grant, Resource, User } from '../../types'
import { AuditTable } from './Audits'

export function Overview({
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
  const denied = audits.filter((audit) => deniedOutcomes.includes(audit.outcome)).length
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
