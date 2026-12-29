<script>
  import { onMount } from 'svelte'
  import { ArrowRight, ArrowUpRight, BookOpen, SlidersHorizontal } from '@lucide/svelte'
  import { cameras } from './certificates.js'
  import { api } from './api.js'
  import ConnectionDetails from './ConnectionDetails.svelte'
  import CopyValue from './CopyValue.svelte'
  import RootDownloads from './RootDownloads.svelte'
  import QuantumLoader from './QuantumLoader.svelte'

  let { session, expired, navigate } = $props()
  let server = $state(null)
  let camera = $state(cameras[0])
  let certificate = $state(null)
  let account = $state(null)
  let loading = $state(true)
  let error = $state('')
  const controller = new AbortController()

  async function refresh() {
    loading = true
    error = ''
    try {
      const options = { signal: controller.signal }
      const [me, current] = await Promise.all([api('/api/v1/me', options), api('/api/v1/account', options)])
      if (me.id !== session.id) return expired()
      server = me.server
      certificate = me.certificate
      account = current
    } catch (err) {
      if (err.status === 401) expired()
      else if (err.name !== 'AbortError') error = err.message
    } finally {
      loading = false
    }
  }

  onMount(() => {
    void refresh()
    return () => controller.abort()
  })
</script>

<header class="page-heading">
  <div>
    <h1>相机连接指南</h1>
    <p>选择相机品牌，按步骤设置安全传输。菜单名称和卡槽因机型与固件而异。</p>
  </div>
</header>

{#if loading}
  <div class="empty"><QuantumLoader label="正在核对相机信息" /></div>
{:else if error}
  <p class="notice danger" role="alert">{error} <button class="link-button" onclick={refresh}>重试</button></p>
{:else}
  <div class="guide">
    <section class="panel">
      <div class="panel-heading">
        <h2 class="row-title"><BookOpen size={18} />连接步骤</h2>
        <div class="brands" role="group" aria-label="查看各品牌连接步骤">
          {#each cameras as entry (entry.name)}
            <button type="button" aria-pressed={camera.name === entry.name} onclick={() => camera = entry}>{entry.name}</button>
          {/each}
        </div>
      </div>
      <div class="panel-body">
        <div class="model">
          <span>以{camera.name} {camera.model} 为例</span>
          <a target="_blank" rel="noopener noreferrer" href={camera.source}>官方手册<ArrowUpRight size={14} /></a>
        </div>
        {#if server.tls === 'off'}
          <p class="notice warning">当前服务器尚未启用 FTPS，无法下载根证书或按本指南建立安全连接。</p>
        {:else}
          <ol>
            <li>
              <h3>下载{camera.name}根证书</h3>
              <RootDownloads {certificate} {expired} bind:selected={camera} />
              {#if certificate?.ready}
                <details>
                  <summary>根证书信息 · {certificate.rootName}</summary>
                  <p>SHA-256 指纹</p>
                  <CopyValue value={certificate.rootSHA256} label="根证书指纹" />
                </details>
              {/if}
              <p>信任链不变时，服务器证书正常续期后通常无需重新导入根证书。</p>
            </li>
            <li>
              <h3>从存储卡导入</h3>
              <p>将 <code>{camera.filename}</code> 放到存储卡根目录。保留文件名和大小写，检查浏览器是否添加了序号或额外扩展名。</p>
              <p>{camera.importSteps}</p>
            </li>
            <li>
              <h3>启用显式 FTPS 和被动模式</h3>
              <p>{camera.settings}</p>
              <p>按相机参数填写域名和端口。请保持服务器证书验证开启，若验证失败，检查相机时间、域名和根证书后再连接。</p>
              {#if camera.caveat}<p>{camera.caveat} <a href={camera.caveatSource} target="_blank" rel="noopener noreferrer">查看说明</a></p>{/if}
            </li>
            <li>
              <h3>试传一张照片</h3>
              <p>确认绑定选题后，发送一张照片。上传记录显示「已入库」后，即可在主站查看。</p>
              <button class="button compact" onclick={() => navigate('uploads')}>查看上传记录 <ArrowRight size={14} /></button>
            </li>
          </ol>
        {/if}
      </div>
    </section>
    <section class="panel">
      <header class="panel-heading">
        <h2 class="row-title"><SlidersHorizontal size={18} />相机参数</h2>
        <button class="button compact" onclick={() => navigate('account')}>{account ? '管理账号' : '创建账号'}</button>
      </header>
      <div class="panel-body">
        <ConnectionDetails {account} {server} showProject />
        <p class="muted">{account ? '密码仅在创建或重置时显示。忘记后可在账号页重置。' : '请先创建 FTP 账号，选择接收照片的选题。'}</p>
      </div>
    </section>
  </div>
{/if}

<style>
  .guide { display: grid; grid-template-columns: minmax(0, 1.38fr) minmax(0, 1fr); align-items: start; gap: 22px; }
  .model, .model a, .brands { display: flex; align-items: center; flex-wrap: wrap; gap: 4px; }
  .model { justify-content: space-between; color: var(--muted); font-size: .9rem; margin-bottom: 20px; }
  .brands { background: var(--subtle); border-radius: 9px; padding: 3px; border: 1px solid var(--line); }
  .brands button { font-size: .9rem; border: 0; background: transparent; color: var(--muted); border-radius: 6px; padding: 6px 12px; }
  .brands button[aria-pressed="true"] { color: var(--accent); background: #eeded3; font-weight: 600; }
  ol { padding: 0; margin: 0; list-style: none; counter-reset: guide; }
  li { counter-increment: guide; position: relative; padding-left: 36px; }
  li + li { margin-top: 23px; }
  li::before { content: counter(guide); position: absolute; left: 0; top: 0; width: 24px; height: 24px; border-radius: 50%; display: grid; place-items: center; color: var(--accent); background: #f7eae1; font: 600 .95rem var(--serif); }
  h3 { font-size: 1rem; font-weight: 600; margin: 0 0 10px; }
  p, details { font-size: .91rem; margin-top: 9px; line-height: 1.68; }
  details, p { color: var(--muted); }
  p.notice { color: #80531a; }
  summary { color: var(--accent); }
  .button { margin-top: 10px; }
  .panel-heading .button { margin-top: 0; }
  .panel:last-child p { border-top: 1px solid var(--line); margin-top: 16px; padding-top: 14px; }
  @container (max-width: 820px) {
    .guide { display: block; }
  }
  @container (max-width: 430px) {
    li { padding-left: 0; }
    li h3 { padding-left: 32px; }
    .brands { width: 100%; }
    .brands button { flex: 1; padding-block: 8px; }
  }
</style>
