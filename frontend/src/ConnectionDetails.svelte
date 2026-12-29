<script>
  import CopyValue from './CopyValue.svelte'

  let { server, account, password, showProject = false } = $props()
</script>

<dl>
  {#if account}
    <dt>FTP 用户名</dt><dd><CopyValue value={account.username} label="用户名" /></dd>
    {#if password}
      <dt>FTP 密码</dt><dd class="secret"><CopyValue value={password} label="密码" /></dd>
    {/if}
  {/if}
  <dt>服务器域名</dt><dd><CopyValue value={server.host} label="服务器域名" /></dd>
  <dt>端口号</dt><dd><CopyValue value={server.port} label="端口号" /></dd>
  <dt>安全协议</dt><dd>{server.tls === 'off' ? 'FTP（明文传输）' : '显式 FTPS / FTPES'}</dd>
  <dt>被动模式</dt><dd>开启（PASV）</dd>
  <dt>目标目录</dt><dd><CopyValue value="/" label="目标目录" /></dd>
  {#if account && showProject}
    <dt>绑定选题</dt><dd>{account.projectTitle} <small class="mono muted">#{account.projectId}</small></dd>
  {/if}
</dl>
{#if server.tls !== 'required'}
  <p class="notice warning">普通 FTP 会明文传输密码和照片。{server.tls === 'off' ? '请联系管理员启用 FTPS。' : '请优先使用显式 FTPS。'}</p>
{/if}

<style>
  dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); align-items: center; gap: 7px clamp(12px, 3vw, 24px); margin: 0; font-size: .94rem; }
  dt { color: var(--muted); }
  dd { margin: 0; }
  .notice { margin: 12px 0 0; font-size: .86rem; }
  .secret { font-weight: 600; font-size: clamp(1.1rem, 4.9vw, 1.7rem); letter-spacing: .075em; }
  @media (max-width: 350px) {
    dd.secret { grid-column: 1 / -1; font-size: 1.35rem; }
  }
</style>
