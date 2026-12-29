<script>
  import { onMount } from 'svelte'
  import { ArrowUpRight, FileClock, FileImage, History, RefreshCw, Search } from '@lucide/svelte'
  import { api, date, size, statuses, projectUploadsUrl } from './api.js'
  import QuantumLoader from './QuantumLoader.svelte'

  let { expired, photoLibUrl, audit = false, compact = false, children } = $props()
  let items = $state([])
  let keyword = $state('')
  let status = $state('')
  let error = $state('')
  let loading = $state(true)
  let refreshing = $state(false)
  let title = $derived(audit ? '审计日志' : '上传记录')
  let entries = $derived(compact ? items.slice(0, 3) : items.filter(matches))
  const controller = new AbortController()

  function matches(row) {
    const state = audit ? String(row.success) : row.status
    const fields = audit ? [row.action, row.detail, row.ip] : [row.fileName, row.projectTitle, row.message]
    return (!status || state === status) && fields.join(' ').toLowerCase().includes(keyword.trim().toLowerCase())
  }

  async function refresh() {
    if (refreshing) return
    refreshing = true
    try {
      items = await api('/api/v1/' + (audit ? 'audit' : 'uploads'), { signal: controller.signal }) || []
      error = ''
    } catch (err) {
      if (err.status === 401) expired()
      else if (err.name !== 'AbortError') error = err.message
    } finally {
      loading = refreshing = false
    }
  }

  onMount(() => {
    void refresh()
    function refreshWhenVisible() {
      if (!document.hidden) void refresh()
    }
    const timer = !audit && setInterval(refreshWhenVisible, 15000)
    document.addEventListener('visibilitychange', refreshWhenVisible)
    return () => {
      document.removeEventListener('visibilitychange', refreshWhenVisible)
      clearInterval(timer)
      controller.abort()
    }
  })
</script>

{#if !compact}
  <header class="page-heading">
    <div>
      <h1>{title}</h1>
      <p>{audit ? '我的最近 100 条操作记录' : '我的最近 50 条上传记录 · 每 15 秒刷新'} · 北京时间</p>
      {#if !audit && photoLibUrl}
        <p>没有图片库查看权限时，可在主站<a href={projectUploadsUrl(photoLibUrl)} target="_blank" rel="noopener noreferrer">开放项目上传</a>中选择选题，查看本人照片。</p>
      {/if}
    </div>
    <button class="button" onclick={refresh} disabled={refreshing}>
      <QuantumLoader busy={refreshing && !loading} label="正在刷新"><RefreshCw size={16} />刷新</QuantumLoader>
    </button>
  </header>
{/if}

<section class="panel">
  {#if compact}
    <header class="panel-heading">
      <h2 class="row-title"><History size={18} />最近上传</h2>
      {@render children?.()}
    </header>
  {:else}
    <div class="panel-heading filters">
      <div class="search">
        <Search size={16} />
        <input type="search" class="toolbar-input" aria-label={'搜索' + title}
          placeholder={audit ? '搜索操作、详情或 IP' : '搜索文件、选题或处理信息'} bind:value={keyword} />
      </div>
      <select class="toolbar-input" aria-label="筛选状态" bind:value={status}>
        <option value="">全部状态</option>
        {#if audit}
          <option value="true">成功</option>
          <option value="false">失败</option>
        {:else}
          {#each Object.entries(statuses) as [key, value]}
            <option value={key}>{value.label}</option>
          {/each}
        {/if}
      </select>
      <span class="form-hint" role="status">共 {entries.length} 条</span>
    </div>
  {/if}

  {#if error}
    <p class="notice danger" role="alert">{error} <button class="link-button" disabled={refreshing} onclick={refresh}>重试</button></p>
  {/if}

  {#if loading}
    <div class="empty"><QuantumLoader label={'正在读取' + title} /></div>
  {:else if !entries.length && !error}
    <div class="empty">
      {#if audit}<FileClock size={26} />{:else}<FileImage size={26} />{/if}
      {#if keyword.trim() || status}
        <span>没有符合条件的记录</span>
      {:else}
        <span>{audit ? '暂无操作记录' : '暂无上传记录，请从相机传送一张照片。'}</span>
      {/if}
    </div>
  {/if}
  {#each entries as item (item.id)}
    {@const state = audit
      ? (item.success ? { label: '成功', style: 'ok' } : { label: '失败', style: 'err' })
      : statuses[item.status] || { label: item.status, style: '' }}
    <div class="row">
      <div class="row-content">
        <div class="row-title">
          <strong>{audit ? item.action : item.fileName}</strong>
          <span class={'status ' + state.style}>{state.label}</span>
        </div>
        {#if audit}
          <div class="metadata">{item.detail}</div>
        {:else}
          <div class="metadata">
            <span>{item.projectTitle}</span>
            <span>{size(item.size)}</span>
          </div>
          {#if item.status === 'SENT' && item.photoId && photoLibUrl}
            <a class="photo" href={photoLibUrl + '/#/photos/' + encodeURIComponent(item.photoId)} target="_blank" rel="noopener noreferrer">
              在主站查看 #{item.photoId}<ArrowUpRight size={14} />
            </a>
          {:else if item.message}
            <p class="metadata" class:failed={item.status === 'FAILED'}>{item.message}</p>
          {/if}
        {/if}
      </div>
      <div class="time">
        <time datetime={item.createdAt}>{date(item.createdAt)}</time>
        {#if audit && item.ip}<span class="mono">{item.ip}</span>{/if}
      </div>
    </div>
  {/each}
</section>

<style>
  .filters { gap: 10px; }
  .search { position: relative; flex: 1 1 220px; min-width: 0; }
  .search :global(svg) { position: absolute; top: calc(50% - 8px); left: 11px; color: var(--muted); }
  .search input { width: 100%; padding-left: 34px; }
  .time { display: grid; text-align: right; gap: 4px; font-size: .85rem; color: var(--muted); }
  time { font-variant-numeric: tabular-nums; }
  .notice { margin: var(--gutter); }
  .failed { color: var(--danger); }
  .photo { display: inline-flex; align-items: center; gap: 4px; margin-top: 5px; font-size: .85rem; }
  @container (max-width: 540px) {
    .time { width: 100%; display: flex; flex-wrap: wrap; gap: 4px 12px; text-align: left; }
    .search { flex-basis: 100%; }
    select { flex: 1; }
  }
</style>
