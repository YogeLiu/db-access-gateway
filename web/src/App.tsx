import { useEffect, useState, type FormEvent } from 'react'
import { api } from './api'
import { Field } from './components/ui'
import Workspace from './Workspace'
import type { User } from './types'

export default function App() {
  const [me, setMe] = useState<User | null>(null)
  const [checking, setChecking] = useState(true)

  useEffect(() => {
    void api<User>('/api/v1/auth/me')
      .then(setMe)
      .catch(() => undefined)
      .finally(() => setChecking(false))
  }, [])

  if (checking) {
    return <div className="bootScreen"><span className="bootMark">DB</span><p>正在连接控制面…</p></div>
  }
  if (!me) return <Login onLogin={setMe} />
  return <Workspace me={me} onLogout={() => setMe(null)} />
}

function Login({ onLogin }: { onLogin: (user: User) => void }) {
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('admin_123')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)

  async function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    setLoading(true)
    try {
      const user = await api<User>('/api/v1/auth/login', { method: 'POST', body: JSON.stringify({ username, password }) })
      onLogin(user)
    } catch (requestError) {
      setError((requestError as Error).message)
    } finally {
      setLoading(false)
    }
  }

  return (
    <div className="loginScreen">
      <section className="loginCard" aria-labelledby="login-title">
        <h2 id="login-title">数据库访问网关</h2>
        <p className="loginIntro">使用账号密码进入你的工作区。</p>
        <form className="form" onSubmit={submit}>
          <Field id="login-username" label="账号" name="username" value={username} onChange={(value) => setUsername(value)} autoComplete="username" autoFocus required />
          <Field id="login-password" label="密码" name="password" type="password" value={password} onChange={(value) => setPassword(value)} autoComplete="current-password" required />
          {error && <div className="loginError" role="alert">{error}</div>}
          <button className="button buttonPrimary buttonFull" type="submit" disabled={loading}>{loading ? '正在登录…' : '进入控制台'}</button>
        </form>
        <div className="loginHint"><span>首次运行</span><code>admin / admin_123</code><small>登录后请立即修改管理员密码</small></div>
      </section>
    </div>
  )
}
