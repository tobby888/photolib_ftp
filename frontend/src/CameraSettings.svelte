<script>
  import { BookOpen, SlidersHorizontal } from '@lucide/svelte'
  import { size } from './api.js'
  import ConnectionDetails from './ConnectionDetails.svelte'
  import RootDownloads from './RootDownloads.svelte'

  let { server, account, certificate, expired, navigate } = $props()
</script>

<section class="panel">
  <header class="panel-heading">
    <h2 class="row-title"><SlidersHorizontal size={18} />相机设置</h2>
    <button class="button compact" onclick={() => navigate('guide')}><BookOpen size={15} />相机连接指南</button>
  </header>
  <div class="panel-body">
    <ConnectionDetails {server} {account} />
    {#if server.tls !== 'off'}
      <div class="roots">
        <h3>下载根证书</h3>
        <RootDownloads {certificate} {expired} />
      </div>
    {/if}
    <details>
      <summary>支持的格式和大小</summary>
      <p>每张照片最大 {size(server.maxBytes)}。RAW 文件由主站转成 JPEG 后入库。</p>
      <p class="formats">{server.extensions.map(ext => ext.replace(/^\./, '').toUpperCase()).join(' · ')}</p>
    </details>
  </div>
</section>

<style>
  .roots, details { border-top: 1px solid var(--line); margin-top: 16px; padding-top: 15px; }
  h3 { font-size: .94rem; font-weight: 600; margin-bottom: 10px; }
  details { font-size: .86rem; color: var(--muted); }
  summary { color: var(--accent); font-size: .91rem; }
  details p { margin-top: 8px; }
  .formats { line-height: 1.7; font-family: var(--mono); }
</style>
