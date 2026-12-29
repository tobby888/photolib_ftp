<script>
  import { onMount } from 'svelte'
  import { api } from './api.js'
  import PageTransition from './PageTransition.svelte'
  import Login from './Login.svelte'
  import ConsoleShell from './ConsoleShell.svelte'
  import AccountPanel from './AccountPanel.svelte'
  import HistoryPanel from './HistoryPanel.svelte'
  import CameraGuide from './CameraGuide.svelte'
  import CertificatePanel from './CertificatePanel.svelte'

  let session = $state(null)
  let pending = $state(true)
  let loginError = $state('')
  let logoutError = $state('')
  let busy = $state(false)
  let pageTransition

  async function loadSession() {
    const params = new URLSearchParams(location.hash.split('?')[1])
    if (params.has('error')) {
      loginError = params.get('error') === 'forbidden'
        ? '该账号暂无访问权限，请联系管理员在 PhotolibIdp 中授权。'
        : '单点登录未完成或已过期，请重新登录。'
      history.replaceState(null, '', location.pathname)
    }
    try {
      session = await api('/api/v1/me')
    } catch (err) {
      if (err.status !== 401) loginError = err.message
    } finally {
      pending = false
    }
  }

  onMount(() => {
    pageTransition.start()
    void loadSession()
  })

  function expired() {
    pageTransition.start()
    session = null
    loginError = '登录会话已过期，请重新登录。'
  }

  async function logout() {
    if (pending) return
    pending = true
    pageTransition.start()
    logoutError = ''
    try {
      await api('/auth/logout', { method: 'POST' })
      session = null
      loginError = ''
    } catch (err) {
      if (err.status === 401) expired()
      else logoutError = '退出失败。' + err.message
    } finally {
      pending = false
    }
  }
</script>

<PageTransition bind:this={pageTransition} {pending} label="正在加载 PhotolibFTP">
  {#if session}
    <ConsoleShell {session} {logout} {busy}>
      {#snippet children(active, navigate)}
        {#if logoutError}<p class="notice danger" role="alert">{logoutError}</p>{/if}
        {#if active === 'account'}
          <AccountPanel bind:busy server={session.server} certificate={session.certificate} photoLibUrl={session.photoLibUrl} {expired} {navigate} />
        {:else if active === 'guide'}
          <CameraGuide {session} {expired} {navigate} />
        {:else if active === 'certificates' && session.admin}
          <CertificatePanel {expired} />
        {:else}
          {#key active}
            <HistoryPanel audit={active === 'audit'} photoLibUrl={session.photoLibUrl} {expired} />
          {/key}
        {/if}
      {/snippet}
    </ConsoleShell>
  {:else if !pending}
    <Login {loginError} />
  {/if}
</PageTransition>
