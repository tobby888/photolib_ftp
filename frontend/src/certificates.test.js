import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { cameras, checkedRoot } from './certificates.js'

const root = await readFile(new URL('../../roots/isrgrootx1.pem', import.meta.url), 'utf8')
const fingerprint = '96BCEC06264976F37460779ACF28C5A7CFE8A3C0AAE11A8FFCEE05C0BDDF08C6'

test('各品牌按相机可识别的文件名下载同一根证书', async () => {
  assert.deepEqual(cameras.map(c => [c.name, c.filename]), [
    ['索尼', 'cacert.pem'], ['佳能', 'ROOT.PEM'], ['尼康', 'ROOT.PEM'],
  ])
  const cert = await checkedRoot(root, fingerprint)
  assert.equal(await cert.text(), root)
})

test('拒绝指纹变化、证书包、错误文档', async () => {
  await assert.rejects(checkedRoot(root, 'A'.repeat(64)), /指纹不一致/)
  await assert.rejects(checkedRoot(root + root, fingerprint), /未返回有效/)
  await assert.rejects(checkedRoot('{"code":"ERROR"}', fingerprint), /未返回有效/)
})
