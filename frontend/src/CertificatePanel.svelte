<script>
  import { onMount } from 'svelte'
  import { RefreshCw, ShieldCheck } from '@lucide/svelte'
  import { api, date } from './api.js'
  import CopyValue from './CopyValue.svelte'
  import QuantumLoader from './QuantumLoader.svelte'

  let { expired } = $props()
  let status = $state(null)
  let loading = $state(true)
  let error = $state('')
  const controller = new AbortController()
  const sources = { manual: '本地证书文件', caddy: 'Caddy', disabled: '未启用' }
  let outdated = $derived(status?.notAfter && new Date(status.notAfter).getTime() <= Date.now())

  async function refresh() {
    loading = true
    try {
      status = await api('/api/v1/certificates/status', { signal: controller.signal })
      error = ''
    } catch (err) {
      if (err.status === 401) expired()
      else if (err.name !== 'AbortError') error = err.message
    } finally {
      loading = false
    }
  }

  onMount(() => {
    void refresh()
    const timer = setInterval(() => { if (!document.hidden && !loading) void refresh() }, 60000)
    return () => {
      clearInterval(timer)
      controller.abort()
    }
  })
</script>

<header class="page-heading">
  <div>
    <h1>证书状态</h1>
    <p>相机连接使用的 FTPS 服务器证书 · 北京时间</p>
  </div>
  <button class="button" onclick={refresh} disabled={loading}>
    <QuantumLoader busy={loading && !!status} label="正在刷新"><RefreshCw size={16} />刷新</QuantumLoader>
  </button>
</header>

{#if error}<p class="notice danger" role="alert">{error}{status ? ' 当前仍显示上次查询结果。' : ''}</p>{/if}
{#if status}
  {#if !status.enabled}
    <p class="notice warning">当前未启用 FTPS。请启用并配置有效证书后再接入相机。</p>
  {:else if outdated}
    <p class="notice danger" role="alert">服务器证书已过期，请立即检查续期任务和证书加载结果。</p>
  {:else if status.expiresSoon}
    <p class="notice warning" role="alert">证书即将到期，请检查续期和加载情况。</p>
  {/if}
  <section class="panel">
    <header class="panel-heading">
      <h2 class="row-title"><ShieldCheck size={18} />FTPS 服务器证书</h2>
      <span class="status">{sources[status.source] || status.source}</span>
    </header>
    <dl class="panel-body">
      <dt>证书域名</dt><dd class="mono">{status.domain || '—'}</dd>
      <dt>签发机构</dt><dd>{status.issuer || '—'}</dd>
      <dt>生效时间</dt><dd>{date(status.notBefore)}</dd>
      <dt>到期时间</dt><dd>{date(status.notAfter)}</dd>
      <dt>剩余天数</dt>
      <dd>
        {#if status.notAfter}
          <span class="status" class:err={outdated} class:warn={!outdated && status.expiresSoon} class:ok={!outdated && !status.expiresSoon}>
            {outdated ? '已过期' : status.daysRemaining + ' 天'}
          </span>
        {:else}—{/if}
      </dd>
      <dt>最近加载</dt><dd>{date(status.lastAttempt)}</dd>
      <dt>加载结果</dt>
      <dd>
        {#if status.warning}
          <span class="status warn">加载失败</span> {status.warning}{status.ready ? '，仍使用上次有效证书。' : ''}
        {:else if status.enabled && status.lastSuccess}
          <span class="status ok">加载成功</span>
        {:else}尚未加载{/if}
      </dd>
      <dt>上次成功</dt><dd>{date(status.lastSuccess)}</dd>
    </dl>
  </section>
  <section class="panel">
    <header class="panel-heading">
      <h2>相机信任的根证书</h2>
      <span class="status" class:ok={status.ready} class:warn={!status.ready}>{status.ready ? '可下载' : '不可下载'}</span>
    </header>
    <dl class="panel-body">
      <dt>根证书名称</dt><dd>{status.rootName || '—'}</dd>
      <dt>SHA-256 指纹</dt><dd>{#if status.rootSHA256}<CopyValue value={status.rootSHA256} label="根证书指纹" />{:else}—{/if}</dd>
    </dl>
  </section>
{:else if loading}
  <div class="empty"><QuantumLoader label="正在读取证书状态" /></div>
{/if}

<style>
  dl { display: grid; grid-template-columns: minmax(110px, 19%) minmax(0, 1fr); gap: 16px; margin: 0; align-items: center; font-size: .94rem; }
  dd { margin: 0; font-variant-numeric: tabular-nums; }
  dt { color: var(--muted); }
  @container (max-width: 460px) {
    dl { display: block; }
    dd { margin-top: 4px; }
    dt { font-size: .85rem; }
    dd + dt { margin-top: 14px; }
  }
</style>
