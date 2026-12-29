<script>
  import { onMount, tick } from 'svelte'
  import { ArrowRight, ArrowRightLeft, ArrowUpRight, FolderOpen, KeyRound, Plus, Trash2, UserRound } from '@lucide/svelte'
  import { api, date, projectUploadsUrl } from './api.js'
  import CameraSettings from './CameraSettings.svelte'
  import ProjectPicker from './ProjectPicker.svelte'
  import ConnectionDetails from './ConnectionDetails.svelte'
  import RootDownloads from './RootDownloads.svelte'
  import QuantumLoader from './QuantumLoader.svelte'
  import HistoryPanel from './HistoryPanel.svelte'

  let { server, certificate, photoLibUrl, expired, navigate, busy = $bindable(false) } = $props()
  let account = $state(null)
  let loading = $state(true)
  let loadError = $state('')
  let username = $state('')
  let projectId = $state('')
  let projects = $state([])
  let checking = $state(false)
  let projectError = $state('')
  let current = $derived(projects.find(p => p.id === account?.projectId))
  let error = $state('')
  let notice = $state('')
  let password = $state('')
  let dialog
  let action = $state('')
  const titles = { change: '更换选题', reset: '重置密码', revoke: '撤销账号' }
  const controller = new AbortController()

  // The account stores a snapshot. Verify availability and attribution against
  // the main site when opening the console, even if no rebind is requested.
  async function refresh() {
    if (checking) return
    checking = true
    projectError = projectId = ''
    try {
      projects = await api('/api/v1/projects', { signal: controller.signal }) || []
    } catch (err) {
      if (err.status === 401) expired()
      else if (err.name !== 'AbortError') projectError = err.message
    } finally {
      checking = false
    }
  }

  async function load() {
    loading = true
    loadError = ''
    try {
      account = await api('/api/v1/account', { signal: controller.signal })
      void refresh()
    } catch (err) {
      if (err.status === 401) expired()
      else loadError = err.message
    } finally {
      loading = false
    }
  }

  onMount(() => {
    void load()
    return () => controller.abort()
  })

  async function open(kind) {
    action = kind
    error = notice = projectId = ''
    if (kind === 'change') void refresh()
    await tick()
    if (!dialog.open) dialog.showModal()
  }

  function close() {
    if (busy) return
    dialog.close()
    action = password = projectId = error = ''
  }

  async function save(event) {
    event.preventDefault()
    if (busy) return
    const request = {
      create: { method: 'POST', body: { username: username.toLowerCase(), projectId } },
      change: { method: 'PUT', body: { projectId } },
      reset: { method: 'POST' },
      revoke: { method: 'DELETE' },
    }
    const kind = action || 'create'
    if (['create', 'change'].includes(kind) && !projectId) return
    busy = true
    error = notice = ''
    try {
      const result = await api('/api/v1/account' + (kind === 'reset' ? '/reset-password' : ''), request[kind])
      if (kind !== 'reset') void refresh()
      if (kind === 'revoke') {
        account = null
        username = ''
        notice = 'FTP 账号已撤销。'
      } else {
        // Keep the generated password out of the persistent account view model.
        const { password: issued, ...details } = result
        account = details
        if (issued) {
          password = issued
          await open('password')
          return
        }
        notice = '已更换接收选题，后续上传将进入新选题。'
      }
      dialog.close()
      projectId = action = ''
    } catch (err) {
      if (err.status === 401) expired()
      else error = err.message
    } finally {
      busy = false
    }
  }
</script>

<svelte:window onpagehide={() => { if (password) close() }} />

<header class="page-heading">
  <div>
    <h1>相机直传</h1>
    <p>相机通过 FTP 上传照片，主站自动收录到指定选题。</p>
  </div>
</header>

{#if notice}<p class="notice success" role="status">{notice}</p>{/if}
{#if loading}
  <div class="empty"><QuantumLoader label="正在读取 FTP 账号" /></div>
{:else if loadError}
  <div class="notice danger" role="alert">{loadError} <button class="link-button" onclick={load}>重试</button></div>
{:else}
  <div class="setup">
    <section class="panel">
      <header class="panel-heading">
        <h2 class="row-title"><UserRound size={18} />{account ? '我的 FTP 账号' : '创建 FTP 账号'}</h2>
        {#if !account}<span class="form-hint">每人限一个账号</span>{/if}
      </header>
      {#if account}
        <div class="panel-body profile">
          <div>
            <strong class="username mono">{account.username}</strong>
            <p class="metadata">创建于 {date(account.createdAt)}</p>
          </div>
          <div class="destination">
            <div class="row-title"><FolderOpen size={16} />接收选题</div>
            <p>{current?.title || account.projectTitle} <small class="mono muted">#{account.projectId}</small></p>
            {#if checking}
              <p class="metadata">正在核对选题状态…</p>
            {:else if projectError}
              <p class="notice warning" role="alert">暂时无法核对选题状态。<button class="link-button" onclick={refresh}>重试</button></p>
            {:else if !current}
              <p class="notice warning" role="alert">该选题已不在可上传列表中，请先更换选题。</p>
            {:else if current.publicPhotosOnly}
              <p class="notice warning">该选题只收公共照片，不署名、不计被引。</p>
            {:else}
              <p class="metadata">照片记在本人名下，首次上传前请确认已登记学号。</p>
            {/if}
            <div class="actions">
              <button class="button compact" onclick={() => open('change')}><ArrowRightLeft size={14} />更换选题</button>
              {#if current && photoLibUrl}
                <a class="button compact ghost" href={projectUploadsUrl(photoLibUrl, current.id)} target="_blank" rel="noopener noreferrer">
                  主站开放项目上传<ArrowUpRight size={14} />
                </a>
              {/if}
            </div>
          </div>
          <div class="actions">
            <button class="button" onclick={() => open('reset')}><KeyRound size={16} />重置密码</button>
            <button class="button destructive" onclick={() => open('revoke')}><Trash2 size={16} />撤销账号</button>
          </div>
        </div>
      {:else}
        <form class="form-stack panel-body" onsubmit={save}>
          <label>
            FTP 用户名
            <input required minlength="3" maxlength="32" pattern={"[a-zA-Z0-9][a-zA-Z0-9_\\-]{2,31}"} placeholder="例如 camera01"
              bind:value={username} disabled={busy} autocomplete="off" autocapitalize="none" spellcheck="false" />
            <span class="form-hint">3 至 32 位，使用英文字母、数字、下划线或连字符，首位为字母或数字。字母统一转为小写。</span>
          </label>
          <ProjectPicker {projects} {refresh} {photoLibUrl} loading={checking} error={projectError} bind:selected={projectId} disabled={busy} />
          {#if error}<p class="notice danger" role="alert">{error}</p>{/if}
          <div class="actions">
            <button class="button primary" type="submit" disabled={busy || !projectId || !username}>
              <QuantumLoader {busy} label="正在创建账号"><Plus size={16} />创建账号</QuantumLoader>
            </button>
            <span class="form-hint">将生成 10 位随机密码，仅显示一次。</span>
          </div>
        </form>
      {/if}
    </section>

    <CameraSettings {server} {account} {certificate} {expired} {navigate} />
  </div>
  {#if account && !password}
    <HistoryPanel {expired} {photoLibUrl} compact>
      <button class="button ghost compact" onclick={() => navigate('uploads')}>全部记录<ArrowRight size={15} /></button>
    </HistoryPanel>
  {/if}
{/if}

<dialog bind:this={dialog} aria-labelledby="action-title" oncancel={event => { if (busy) event.preventDefault(); else close() }}>
  {#if action === 'password'}
    <h2 id="action-title">保存相机密码</h2>
    <p class="notice warning">密码仅显示这一次。请在相机中填写以下信息，忘记密码后需要重置。</p>
    <ConnectionDetails {account} {server} {password} showProject />
    {#if server.tls !== 'off'}
      <h3>下载根证书</h3>
      <RootDownloads {certificate} {expired} />
    {/if}
    <div class="dialog-actions">
      <button class="button" onclick={close}>我已保存</button>
      <button class="button primary" onclick={() => { close(); navigate('guide') }}>已保存，查看连接指南<ArrowRight size={15} /></button>
    </div>
  {:else if action}
    <form onsubmit={save}>
      <h2 id="action-title">{titles[action]}</h2>
      {#if action === 'change'}
        <div class="form-stack">
          <p class="muted">当前选题为「{current?.title || account.projectTitle}」。已开始传输的照片仍会传到原选题。</p>
          <ProjectPicker {projects} {refresh} {photoLibUrl} loading={checking} error={projectError} current={account.projectId} bind:selected={projectId} disabled={busy} />
        </div>
      {:else if action === 'reset'}
        <p>重置后，<strong class="mono">{account.username}</strong> 的旧密码将立即失效。请在相机上同步更新密码。</p>
      {:else if action === 'revoke'}
        <p>确定撤销 FTP 账号 <strong class="mono">{account.username}</strong> 吗？相机将无法再使用此账号上传照片。</p>
      {/if}
      {#if error}<p class="notice danger" role="alert">{error}</p>{/if}
      <div class="dialog-actions">
        <button class="button" type="button" onclick={close} disabled={busy}>取消</button>
        <button class="button" class:destructive={action === 'revoke'} class:primary={action !== 'revoke'}
          type="submit" disabled={busy || (action === 'change' && !projectId)}>
          <QuantumLoader {busy} label="正在提交">确认{titles[action]}</QuantumLoader>
        </button>
      </div>
    </form>
  {/if}
</dialog>

<style>
  .setup { display: grid; gap: 22px; align-items: start; grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr); }
  .profile { display: grid; gap: 22px; }
  .username { font-size: 1.5rem; }
  .destination { padding-block: 18px; border-block: 1px solid var(--line); }
  .destination .row-title { color: var(--muted); font-size: .86rem; gap: 6px; }
  .destination p { margin-block: 6px 14px; }
  .destination small { font-size: .85rem; white-space: nowrap; }
  .actions .destructive { margin-left: auto; }
  .form-stack .notice { margin-bottom: 0; }
  dialog form > .notice { margin-top: 14px; }
  dialog h3 { margin: 16px 0 10px; padding-top: 14px; border-top: 1px solid var(--line); font-size: .95rem; }
  @container (max-width: 760px) {
    .setup { display: block; }
  }
  @media (max-width: 460px) {
    .dialog-actions .button { flex-grow: 1; }
  }
</style>
