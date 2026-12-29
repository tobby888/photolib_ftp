<script>
  import { Download } from '@lucide/svelte'
  import { cameras, downloadRoot } from './certificates.js'
  import QuantumLoader from './QuantumLoader.svelte'

  let { certificate, expired, selected = $bindable() } = $props()
  let pending = $state('')
  let error = $state('')

  async function download(camera) {
    if (pending) return
    selected = camera
    pending = camera.name
    error = ''
    try {
      await downloadRoot(camera.filename, certificate.rootSHA256)
    } catch (err) {
      if (err.status === 401) expired()
      else error = err instanceof TypeError ? '无法连接到证书服务，请检查网络后重试。' : err.message
    } finally {
      pending = ''
    }
  }
</script>

{#if certificate?.ready}
  <div class="downloads" role="group" aria-label="按相机品牌下载根证书">
    {#each cameras as camera (camera.name)}
      <button type="button" class="button" disabled={!!pending} onclick={() => download(camera)}
        aria-label={'下载' + camera.name + '根证书 ' + camera.filename}>
        <QuantumLoader busy={pending === camera.name} label="正在核对证书指纹">
          <span><Download size={14} />{camera.name}</span>
          <small>{camera.filename}</small>
        </QuantumLoader>
      </button>
    {/each}
  </div>
  {#if error}<p class="notice danger" role="alert">{error}</p>{/if}
{:else}
  <p class="notice warning" role="status">当前没有可下载的 CA 根证书，请联系管理员核对 FTPS 证书链。</p>
{/if}

<style>
  .downloads { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 7px; }
  .downloads .button { display: grid; gap: 2px; padding: 8px 2px; justify-items: center; }
  .button span { display: inline-flex; align-items: center; gap: 6px; font-weight: 600; }
  .button small { color: var(--muted); font: .78rem/1.4 var(--mono); }
  .notice { margin: 8px 0 0; }
  @media (max-width: 345px) {
    .downloads { grid-template-columns: 1fr; }
    .downloads .button { display: flex; gap: 14px; justify-content: space-between; padding-inline: 14px; }
  }
</style>
