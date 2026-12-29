import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { chromium } from 'playwright'
import { preview } from 'vite'

// Browser contract test. No IdP, camera, MySQL or PhotoLib credentials required.
// Run npx playwright install chromium once, then npm run test:browser.
test('相机账号从创建到撤销，验证单次密码、选题、入库与个人审计', async t => {
  const server = await preview({
    preview: { host: '127.0.0.1', headers: { 'Referrer-Policy': 'no-referrer' } },
  })
  t.after(() => server.close())
  const origin = new URL(server.resolvedUrls.local[0]).origin
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } })
  page.setDefaultTimeout(6000)
  const errors = []
  page.on('pageerror', err => errors.push(err.message))

  const createdAt = '2026-12-28T04:09:17Z'
  const pem = await readFile(new URL('../../roots/isrgrootx1.pem', import.meta.url), 'utf8')
  const certificate = {
    ready: true, rootName: 'ISRG Root X1',
    rootSHA256: '96BCEC06264976F37460779ACF28C5A7CFE8A3C0AAE11A8FFCEE05C0BDDF08C6',
  }
  let signedIn = false
  let account = null
  const projects = [
    { id: '1', title: '校园银杏季', publicPhotosOnly: false },
    { id: '98766409998877556', title: '新年音乐会', publicPhotosOnly: true },
  ]
  const user = {
    certificate, admin: false,
    id: '24', username: 'photo24', displayName: '摄影师', photoLibUrl: origin, idpUrl: origin,
    server: { host: 'ftp.photowarehouse.cn', port: 21, tls: 'required', maxBytes: 104857600, extensions: ['jpg', 'arw'] },
  }
  const uploads = [
    { id: 'a', fileName: 'DSC_1.ARW', projectTitle: projects[0].title, status: 'SENT', size: 15432256, photoId: '2100000000000000124', createdAt },
    { id: 'b', fileName: 'DSC_2.JPG', projectTitle: projects[0].title, status: 'FAILED', size: 1024, message: '图片损坏', createdAt },
  ]
  const audit = [{ id: '1', action: '相机登录', success: false, ip: '::1', createdAt, detail: '凭据失效' }]

  await page.route(/\/(api\/v1|auth)\//, route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    const method = req.method()
    if (method !== 'GET' && req.headers().origin !== origin) errors.push('错误的写请求来源')
    const ok = data => route.fulfill({ json: { code: 'OK', data } })
    if (!signedIn) return route.fulfill({ status: 401, json: { code: 'UNAUTHORIZED' } })
    if (path === '/auth/logout') {
      signedIn = false
      return ok(null)
    }
    if (path === '/api/v1/me') return ok(user)
    if (path === '/api/v1/certificates/status' && user.admin) return ok({
      ...certificate, enabled: true, issuer: 'R12', domain: user.server.host, source: 'caddy',
      notBefore: createdAt, notAfter: new Date(Date.now() + 86400000 * 5).toISOString(),
      daysRemaining: 5, expiresSoon: true, lastAttempt: createdAt, lastSuccess: createdAt, warning: '',
    })
    if (['/api/v1/certificates/cacert.pem', '/api/v1/certificates/ROOT.PEM'].includes(path)) {
      return route.fulfill({ contentType: 'application/x-pem-file', body: pem })
    }
    if (path === '/api/v1/projects') return ok(projects)
    if (path === '/api/v1/uploads') return ok(uploads)
    if (path === '/api/v1/audit') return ok(audit)
    if (path === '/api/v1/account/reset-password') return ok({ ...account, password: 'secondpass' })
    if (path === '/api/v1/account') {
      if (method === 'DELETE') account = null
      if (method === 'POST' || method === 'PUT') {
        const body = req.postDataJSON()
        const p = projects.find(row => row.id === body.projectId)
        account = {
          username: body.username || account.username, projectId: p.id,
          projectTitle: p.title, publicPhotosOnly: p.publicPhotosOnly, createdAt,
        }
        if (method === 'POST') return ok({ ...account, password: 'firstpass2' })
      }
      return ok(account)
    }
    errors.push('未预期的请求 ' + path)
    return route.abort()
  })

  const button = name => page.getByRole('button', { name, exact: true })
  const visible = text => page.getByText(text, { exact: true }).first().waitFor({ state: 'visible' })
  const fitsScreen = async () => assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))

  await page.goto(origin + '/#login?error=failed')
  await visible('登录 PhotolibFTP')
  assert.equal(await page.getByRole('link', { name: '前往单点登录' }).getAttribute('href'), '/auth/login')
  signedIn = true
  await page.reload()
  await visible('创建 FTP 账号')
  assert.equal(await button('证书状态').count(), 0)
  await page.getByPlaceholder('例如 camera01').fill('Photo-LiB_2')
  await page.getByRole('radio').first().check()
  assert.equal(await page.getByRole('link', { name: '前往主站补录' }).getAttribute('href'), origin + '/#/open-project-upload?projectId=1')
  await fitsScreen()
  await page.setViewportSize({ width: 375, height: 812 })
  await page.getByRole('searchbox').fill('新年')
  assert.ok(await button('创建账号').isDisabled())
  await page.getByRole('radio').first().check()
  await visible('该选题只收公共照片，不署名、不计被引。')
  await button('创建账号').click()
  await visible('firstpass2')
  const dialog = page.getByRole('dialog')
  assert.match(await dialog.innerText(), /ftp\.photowarehouse\.cn/)
  assert.equal(await dialog.getByText('21', { exact: true }).count(), 1)
  assert.equal(account.username, 'photo-lib_2')
  assert.equal(account.projectId, projects[1].id)
  await fitsScreen()
  await button('已保存，查看连接指南').click()
  assert.equal(await page.getByText('firstpass2').count(), 0)
  await visible('以索尼 α1 II 为例')
  await fitsScreen()
  for (const [brand, filename] of [['索尼','cacert.pem'], ['佳能','ROOT.PEM'], ['尼康','ROOT.PEM']]) {
    const received = page.waitForEvent('download')
    await button('下载' + brand + '根证书 ' + filename).click()
    const download = await received
    assert.equal(download.suggestedFilename(), filename)
    assert.equal(await readFile(await download.path(), 'utf8'), pem)
    await visible('下载' + brand + '根证书')
  }
  await button('管理账号').click()
  await visible('最近上传')
  assert.equal(await page.getByRole('link', { name: '主站开放项目上传' }).getAttribute('href'), origin + '/#/open-project-upload?projectId=' + projects[1].id)
  await fitsScreen()
  await page.setViewportSize({ width: 1440, height: 900 })
  projects.pop()
  await page.reload()
  await visible('该选题已不在可上传列表中，请先更换选题。')
  await button('更换选题').click()
  await page.getByRole('radio').first().check()
  await button('确认更换选题').click()
  await visible('已更换接收选题，后续上传将进入新选题。')
  assert.equal(account.projectId, '1')
  await button('重置密码').click()
  await button('确认重置密码').click()
  await visible('secondpass')
  await page.keyboard.press('Escape')
  await button('全部记录').click()
  await visible('DSC_2.JPG')
  assert.equal(await page.getByRole('link', { name: /在主站查看/ }).getAttribute('href'), origin + '/#/photos/2100000000000000124')
  assert.equal(await page.getByRole('link', { name: '开放项目上传' }).getAttribute('href'), origin + '/#/open-project-upload')
  await page.getByRole('combobox').selectOption('FAILED')
  assert.equal(await page.getByText('DSC_1.ARW').count(), 0)
  await page.setViewportSize({ width: 375, height: 812 })
  await button('打开导航').click()
  await button('审计日志').click()
  await visible('凭据失效')
  await fitsScreen()
  await button('打开导航').click()
  await button('相机直传').click()
  await button('撤销账号').click()
  await button('确认撤销账号').click()
  await visible('创建 FTP 账号')
  assert.equal(account, null)
  user.admin = true
  await page.reload()
  await button('打开导航').click()
  await button('证书状态').click()
  await visible('加载成功')
  await visible('ISRG Root X1')
  await visible('5 天')
  assert.match(await page.getByRole('alert').innerText(), /到期/)
  await fitsScreen()
  certificate.ready = false
  await button('打开导航').click()
  await button('相机连接指南').click()
  await visible('当前没有可下载的 CA 根证书，请联系管理员核对 FTPS 证书链。')
  assert.equal(await button('下载索尼根证书 cacert.pem').count(), 0)
  await button('打开导航').click()
  await button('退出登录').click()
  await visible('登录 PhotolibFTP')
  assert.equal(signedIn, false)
  assert.deepEqual(errors, [])
})
