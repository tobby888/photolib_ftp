// Keep account credentials and personal records out of the browser's HTTP cache.
export async function api(path, { method = 'GET', body, signal } = {}) {
  let response
  try {
    response = await fetch(path, {
      method, signal,
      cache: 'no-store',
      credentials: 'same-origin',
      headers: {
        Accept: 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        ...(body ? { 'Content-Type': 'application/json' } : {}),
      },
      body: body ? JSON.stringify(body) : undefined,
    })
  } catch (err) {
    if (err.name === 'AbortError') throw err
    throw new Error('无法连接到相机直传服务，请检查网络后重试。')
  }
  if (response.status === 204) return null
  const result = await response.json().catch(() => null)
  if (!response.ok || result?.code !== 'OK') {
    const error = new Error(result?.message || `服务响应异常（HTTP ${response.status}）`)
    error.status = response.status
    error.code = result?.code
    throw error
  }
  return result.data ?? null
}

const beijing = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', dateStyle: 'medium', timeStyle: 'medium',
})

export function date(value) {
  return value ? beijing.format(new Date(value)) : '—'
}

export function size(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return '—'
  if (bytes < 1024) return bytes + ' B'
  const power = Math.min(3, Math.floor(Math.log2(bytes) / 10))
  return Number((bytes / (1024 ** power)).toFixed(1)) + ' ' + ['B', 'KB', 'MB', 'GB'][power]
}

export const statuses = {
  QUEUED: { label: '排队中', style: '' },
  SENDING: { label: '处理中', style: 'info' },
  RETRY: { label: '等待重试', style: 'warn' },
  SENT: { label: '已入库', style: 'ok' },
  FAILED: { label: '失败', style: 'err' },
}

export function relatedProjects(projects, keyword) {
  const query = keyword.trim().toLowerCase()
  return projects.filter(p => p.title.toLowerCase().includes(query) || String(p.id).includes(query))
}

// PhotoLib uses a hash router. Keep Snowflake IDs as decimal strings end to end.
export function projectUploadsUrl(site, projectId) {
  const query = projectId ? '?projectId=' + encodeURIComponent(projectId) : ''
  return site + '/#/open-project-upload' + query
}
