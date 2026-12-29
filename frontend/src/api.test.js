import test from 'node:test'
import assert from 'node:assert/strict'
import { api, date, relatedProjects, size } from './api.js'

test('筛选保留主站选题编号精度，支持中文、英文和编号', () => {
  const projects = [
    { id: '91027359931656391', title: 'PhotoLab 校园展览' },
    { id: '209', title: '花季' },
  ]
  for (const query of [' 校园 ', 'photolab', '656391']) {
    assert.deepEqual(relatedProjects(projects, query), [projects[0]])
  }
  assert.deepEqual(relatedProjects(projects, ''), projects)
  assert.deepEqual(relatedProjects(projects, '运动会'), [])
})

test('时间采用北京时间，容量按相机服务的 1024 倍率展示', () => {
  assert.match(date('2026-12-31T16:30:12Z'), /2027.*1.*1.*00:30:12/)
  assert.equal(size(100 * 1024 * 1024), '100 MB')
  assert.equal(size(0), '0 B')
  assert.equal(size(1536), '1.5 KB')
})

test('账号请求只发给同源服务，不缓存一次性密码', async t => {
  const body = { username: 'test01', projectId: '91027359931656391' }
  const data = { ...body, password: 'testsecret' }
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({ code: 'OK', data }))
  assert.deepEqual(await api('/api/v1/account', { method: 'POST', body }), data)
  const [url, options] = fetch.mock.calls[0].arguments
  assert.equal(url, '/api/v1/account')
  assert.equal(options.method, 'POST')
  assert.equal(options.cache, 'no-store')
  assert.equal(options.credentials, 'same-origin')
  assert.equal(options.headers['Content-Type'], 'application/json')
  assert.deepEqual(JSON.parse(options.body), body)
})

test('无账号、会话过期、网关异常不能混淆', async t => {
  const responses = [
    Response.json({ code: 'OK', data: null }),
    Response.json({ code: 'UNAUTHORIZED', message: '请登录' }, { status: 401 }),
    new Response('<html></html>', { status: 502 }),
  ]
  t.mock.method(globalThis, 'fetch', async () => responses.shift())
  assert.equal(await api('/api/v1/account'), null)
  await assert.rejects(api('/api/v1/account'), { status: 401, message: '请登录' })
  await assert.rejects(api('/api/v1/account'), { status: 502 })
})
