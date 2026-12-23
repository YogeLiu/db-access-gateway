// Run after npm run build, with CHROME_BIN pointing to an existing Chrome binary.
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { readFile, mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, extname } from 'node:path'
import { spawn } from 'node:child_process'

assert.ok(process.env.CHROME_BIN, 'Set CHROME_BIN; this test never installs a browser')

function browserTest() {
  const calls = []
  const writes = []
  let slowNext = false
  let failNext = false
  let aborted = 0
  window.fetch = (path, init = {}) => {
    const url = new URL(path, location.origin)
    calls.push(url.pathname + url.search)
    const audit = url.pathname.endsWith('/audits')
    const slow = audit && slowNext
    const fail = audit && failNext
    if (audit) { slowNext = false; failNext = false }
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        let body = []
        if (url.pathname.endsWith('/auth/me')) body = { id: 'admin', username: 'admin', role: 'admin', status: 'active' }
        const sent = init.body ? JSON.parse(init.body) : undefined
        if (init.method && init.method !== 'GET') writes.push({ method: init.method, path: url.pathname, body: sent })
        if (url.pathname.endsWith('/admin/users')) body = init.method === 'POST' ? {} : [{ id: 'u1', username: 'alice', display_name: 'Alice', role: 'user', status: 'active', password_set: true, created_at: '2026-10-20T00:00:00Z' }]
        if (url.pathname.endsWith('/admin/resources')) body = ['orders', 'billing'].map((key, i) => ({ id: 'r' + i, resource_key: key, display_name: key, host: 'db', port: 3306, database_name: key, username: 'app', password_set: true, tls_mode: 'required', max_rows: 1000, max_write_rows: 100, statement_timeout_ms: 10000, enabled: true, version: 3 }))
        if (url.pathname.endsWith('/tables')) body = ['members']
        if (url.pathname.endsWith('/fields')) body = [{ table_name: 'members', column_name: 'phone', data_type: 'varchar', table_type: 'BASE TABLE' }]
        if (url.pathname.endsWith('/masking') && !sent) body = [{ table_name: 'members', column_name: 'phone', mode: 'partial', keep_prefix: 3, keep_suffix: 4 }]
        if (audit) {
          const second = url.searchParams.get('cursor') === '21'
          body = { items: [{ id: second ? 20 : 22, request_id: 'request', tool: 'query_sql', sql_text: slow ? 'stale-response' : second ? 'second-page' : 'first-page', outcome: 'SUCCEEDED', created_at: '2026-10-20T00:00:00Z' }], page_size: 20, next_cursor: second ? '' : '21' }
        }
        if (fail) body = { error: { message: 'synthetic audit timeout' } }
        resolve(new Response(JSON.stringify(body), { status: fail ? 503 : 200, headers: { 'Content-Type': 'application/json' } }))
      }, slow ? 300 : 10)
      init.signal?.addEventListener('abort', () => { clearTimeout(timer); aborted++; reject(new DOMException('Aborted', 'AbortError')) }, { once: true })
    })
  }
  const check = (value, message) => { if (!value) throw new Error(message) }
  let stage = 'initial resource page'
  const wait = async (predicate) => {
    for (let i = 0; i < 300; i++) { if (predicate()) return; await new Promise((resolve) => setTimeout(resolve, 10)) }
    throw new Error(`Timed out: ${stage}; calls=${JSON.stringify(calls)}; text=${document.body.textContent.slice(-800)}`)
  }
  const auditCalls = () => calls.filter((path) => path.includes('/admin/audits'))
  const baseCalls = () => calls.filter((path) => /\/admin\/(users|resources|grants)$/.test(path))
  const nav = (label) => [...document.querySelectorAll('.navItem')].find((el) => el.textContent.includes(label)).click()
  const pageButton = (label) => [...document.querySelectorAll('[aria-label="审计分页"] button')].find((el) => el.textContent === label)
  const ready = () => document.querySelector('.buttonRefresh') && !document.querySelector('.buttonRefresh').disabled
  window.addEventListener('load', async () => {
    const result = document.createElement('pre')
    result.id = 'browser-test-result'
    result.hidden = true
    try {
      await wait(ready)
      check(auditCalls().length === 0, 'resource page fetched audits on mount')
      stage = 'resource refresh'
      document.querySelector('.buttonRefresh').click()
      await wait(() => baseCalls().length >= 6 && ready())
      check(auditCalls().length === 0, 'unrelated refresh fetched audits')
      stage = 'first audit page'
      nav('审计记录')
      await wait(() => document.body.textContent.includes('first-page') && ready())
      const baseCount = baseCalls().length
      stage = 'next page'
      pageButton('下一页').click()
      await wait(() => document.body.textContent.includes('second-page') && ready())
      check(auditCalls().at(-1).includes('cursor=21'), 'next cursor was not passed unchanged')
      check(pageButton('下一页').disabled, 'last page permits another request')
      check(baseCalls().length === baseCount, 'audit pagination refreshed unrelated data')
      stage = 'previous page'
      pageButton('上一页').click()
      await wait(() => document.body.textContent.includes('first-page') && ready())
      stage = 'abort slow fetch'
      slowNext = true
      document.querySelector('.buttonRefresh').click()
      await wait(() => document.body.textContent.includes('正在加载审计记录'))
      nav('数据库资源')
      await wait(() => location.hash === '#resources')
      nav('审计记录')
      await wait(() => document.body.textContent.includes('first-page') && ready())
      await new Promise((resolve) => setTimeout(resolve, 350))
      check(aborted > 0, 'leaving audit view did not abort the old fetch')
      check(!document.body.textContent.includes('stale-response'), 'stale fetch replaced current data')
      stage = 'audit error'
      failNext = true
      document.querySelector('.buttonRefresh').click()
      await wait(() => document.body.textContent.includes('synthetic audit timeout') && ready())
      nav('数据库资源')
      await wait(() => location.hash === '#resources' && !document.body.textContent.includes('synthetic audit timeout'))
      const button = (label) => [...document.querySelectorAll('button')].find((el) => el.textContent.trim().startsWith(label))
      const set = (element, value) => {
        const type = element instanceof HTMLSelectElement ? HTMLSelectElement : HTMLInputElement
        Object.getOwnPropertyDescriptor(type.prototype, 'value').set.call(element, value)
        element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
      }
      const settle = () => new Promise((resolve) => setTimeout(resolve, 30))
      const lastWrite = () => writes.at(-1)
      stage = 'create user'
      nav('用户账号')
      await wait(() => button('＋ 注册用户') && ready())
      button('＋ 注册用户').click()
      await wait(() => document.getElementById('create-username'))
      set(document.getElementById('create-username'), 'bob'); await settle()
      set(document.getElementById('create-password'), 'bob_12345'); await settle()
      button('创建账号').click()
      await wait(() => writes.length === 1 && !document.querySelector('.modal') && ready())
      check(lastWrite().body.username === 'bob' && lastWrite().body.password === 'bob_12345', 'wrong user payload')
      stage = 'edit resource'
      nav('数据库资源')
      await wait(() => button('编辑'))
      button('编辑').click()
      await wait(() => document.getElementById('resource-port'))
      set(document.getElementById('resource-port'), '3307'); await settle()
      button('保存修改').click()
      await wait(() => writes.length === 2 && !document.querySelector('.modal') && ready())
      check(lastWrite().method === 'PATCH' && lastWrite().body.port === 3307 && lastWrite().body.version === 3 && lastWrite().body.resource_key === 'orders' && !('databases' in lastWrite().body), 'wrong resource payload')
      stage = 'batch grant'
      nav('授权策略')
      await wait(() => document.getElementById('grant-principal'))
      set(document.getElementById('grant-principal'), 'u1'); await settle()
      document.querySelector('[aria-label="选择当前页资源"]').click(); await settle()
      button('授权所选资源').click()
      await wait(() => document.getElementById('grant-row-limit'))
      set(document.getElementById('grant-row-limit'), ''); await settle()
      button('确认授权（2 项）').click()
      await wait(() => writes.length === 4 && !document.querySelector('.modal') && ready())
      check(writes.slice(2).map((write) => write.body.resource_id).join() === 'r0,r1' && lastWrite().body.principal_id === 'u1' && lastWrite().body.row_limit === null, 'wrong grant payload')
      stage = 'masking rule'
      nav('字段脱敏')
      await wait(() => document.querySelector('.maskingToolbar select'))
      set(document.querySelector('.maskingToolbar select'), 'r0')
      await wait(() => [...document.querySelectorAll('option')].some((el) => el.value === 'members'))
      set(document.querySelectorAll('.maskingToolbar select')[1], 'members')
      await wait(() => document.body.textContent.includes('保留前 3 / 后 4 位'))
      button('设置脱敏').click()
      await wait(() => document.querySelector('.modal'))
      check(document.querySelector('.modal').textContent.includes('脱敏结果：138****5678'), 'wrong partial preview')
      const [modeSelect, formatSelect] = document.querySelectorAll('.modal select')
      check(modeSelect.value === 'partial' && formatSelect.value === 'phone', 'editor did not load the saved rule')
      set(formatSelect, 'id'); await settle()
      check(document.querySelector('.modal').textContent.includes('脱敏结果：1381****5678'), 'format preset not applied')
      button('保存规则').click()
      await wait(() => writes.length === 5 && !document.querySelector('.modal'))
      check(lastWrite().body.keep_prefix === 4 && lastWrite().body.keep_suffix === 4 && lastWrite().body.column_name === 'phone', 'wrong masking payload')
      result.textContent = 'PASS: audit navigation, pagination, abort and error isolation; user, resource, grant and masking forms'
    } catch (error) { result.textContent = 'FAIL: ' + error.message }
    document.body.appendChild(result)
  })
}

const dist = new URL('../dist/', import.meta.url)
const html = (await readFile(new URL('index.html', dist), 'utf8')).replace('<head>', `<head><script>location.hash='#resources';(${browserTest.toString()})()</script>`)
const server = createServer(async (req, res) => {
  try {
    if (req.url === '/') { res.setHeader('Content-Type', 'text/html'); res.end(html); return }
    const path = new URL('.' + req.url, dist)
    assert.ok(path.href.startsWith(dist.href))
    res.setHeader('Content-Type', extname(path.pathname) === '.js' ? 'text/javascript' : 'text/css')
    res.end(await readFile(path))
  } catch { res.statusCode = 404; res.end() }
})
const profile = await mkdtemp(join(tmpdir(), 'audit-browser-'))
try {
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  const output = await new Promise((resolve, reject) => {
    const child = spawn(process.env.CHROME_BIN, ['--headless', '--no-first-run', '--disable-background-networking', '--disable-gpu', `--user-data-dir=${profile}`, '--dump-dom', '--window-size=1600,1000', ...(process.env.BROWSER_SCREENSHOT ? ['--screenshot=' + process.env.BROWSER_SCREENSHOT] : []), '--virtual-time-budget=10000', `http://127.0.0.1:${server.address().port}/`])
    let stdout = ''
    child.stdout.on('data', (data) => { stdout += data })
    child.stderr.resume()
    child.on('error', reject)
    const timer = setTimeout(() => { child.kill(); reject(new Error('Chrome timed out')) }, 30000)
    child.on('close', () => { clearTimeout(timer); resolve(stdout) })
  })
  const result = output.match(/<pre id="browser-test-result"[^>]*>([^<]+)<\/pre>/)?.[1]
  assert.ok(result?.startsWith('PASS:'), result || 'Browser test did not finish')
  console.log(result)
} finally {
  await new Promise((resolve) => server.close(resolve))
  await rm(profile, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 })
}
