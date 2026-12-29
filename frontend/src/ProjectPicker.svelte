<script>
  import { RefreshCw, Search } from '@lucide/svelte'
  import { relatedProjects, projectUploadsUrl } from './api.js'
  import QuantumLoader from './QuantumLoader.svelte'

  let { selected = $bindable(''), current = '', disabled, projects, refresh, loading, error, photoLibUrl } = $props()
  let keyword = $state('')
  let filtered = $derived(relatedProjects(projects, keyword))
  let selection = $derived(filtered.find(p => p.id === selected))

  function search(event) {
    // A narrowed result set must never submit a selection hidden by the filter.
    if (!relatedProjects(projects, event.currentTarget.value).some(p => p.id === selected)) {
      selected = ''
    }
  }
</script>

<div class="picker">
  <div class="row-title">
    <label for="find-project">接收选题</label>
    {#if !loading && !error}<span class="form-hint">{projects.length} 个进行中</span>{/if}
    <button type="button" class="icon-button" title="刷新选题" aria-label="刷新选题" disabled={loading || disabled} onclick={refresh}>
      <RefreshCw size={15} />
    </button>
  </div>
  <div class="search">
    <Search size={16} />
    <input id="find-project" type="search" placeholder="搜索选题名称或编号" bind:value={keyword} oninput={search} disabled={loading || disabled} />
  </div>
  {#if loading}
    <div class="empty"><QuantumLoader label="正在读取选题" /></div>
  {:else if error}
    <p class="notice danger" role="alert">{error} <button type="button" class="link-button" onclick={refresh}>重试</button></p>
  {:else if !projects.length}
    <p class="empty">暂无可接收照片的选题，请在主站确认选题进度与权限。</p>
  {:else}
    {#if current && !projects.some(p => p.id === current)}
      <p class="notice warning">原选题已不在可选列表中，请选择新的接收选题。</p>
    {/if}
    <div class="options" role="radiogroup" aria-label="进行中的选题">
      {#each filtered as project (project.id)}
        <label class="option" class:selected={selected === project.id} class:current={current === project.id}>
          <input type="radio" name="project" value={project.id} bind:group={selected} disabled={disabled || current === project.id} />
          <span>{project.title} <small class="mono muted">#{project.id}</small></span>
          {#if current === project.id}
            <span class="status">当前</span>
          {:else if project.publicPhotosOnly}
            <span class="status warn">仅公共照片</span>
          {/if}
        </label>
      {:else}
        <p class="empty">未找到匹配的选题</p>
      {/each}
    </div>
    {#if selection?.publicPhotosOnly}
      <p class="notice warning" role="status">该选题只收公共照片，不署名、不计被引。</p>
    {:else if selection && photoLibUrl}
      <p class="form-hint">照片记在本人名下。尚未登记学号时，请先<a href={projectUploadsUrl(photoLibUrl, selection.id)} target="_blank" rel="noopener noreferrer">前往主站补录</a>。</p>
    {/if}
  {/if}
</div>

<style>
  .picker { display: grid; gap: 8px; min-width: 0; }
  .icon-button { margin-left: auto; min-height: 26px; width: 26px; }
  .search { position: relative; }
  .search :global(svg) { position: absolute; left: 11px; top: calc(50% - 8px); color: var(--muted); }
  .picker .search input { padding-left: 34px; }
  .options { max-height: min(236px, 32dvh); overflow-y: auto; overscroll-behavior: contain; border: 1px solid var(--line); border-radius: 9px; }
  .picker label.option { display: flex; align-items: center; gap: 10px; min-height: 46px; padding: 9px 12px; cursor: pointer; font-weight: 400; }
  .picker input[type="radio"] { width: 15px; }
  .option + .option { border-top: 1px solid var(--line); }
  .option:hover { background: var(--subtle); }
  .option.selected { background: #fbf2ec; color: var(--accent); }
  .picker label.current { color: var(--muted); background: var(--subtle); cursor: default; }
  .status { margin-left: auto; flex: none; }
  .empty { padding-block: 22px; }
  .notice { margin: 0; }
</style>
