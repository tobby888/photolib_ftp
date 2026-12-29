export const cameras = [
  {
    name: '索尼', model: 'α1 II', filename: 'cacert.pem',
    importSteps: '将卡插入插槽 1。在网络菜单打开「网络选项」，进入「导入根证书」，选「FTP 功能」并确认。',
    settings: '在「FTP 传输功能」的服务器设置中，将安全协议设为「开（FTPES）」或「开（FTPS）」，根证书报错时选「不连接」。将被动模式设为「开」。',
    source: 'https://helpguide.sony.net/di/ftp_2440/v1/zh-cn/contents/root_certificate.html',
  },
  {
    name: '佳能', model: 'EOS R3', filename: 'ROOT.PEM',
    importSteps: '双卡相机优先读取播放用卡。在网络设置中依次进入「连接选项设置」「FTP 传输设置」「设定根证书」，选择从存储卡加载。',
    settings: '在 FTP 连接向导中将传输模式设为 FTPS，启用被动模式。登录方式选择用户名和密码，目标选根文件夹。',
    source: 'https://cam.start.canon/zh/C010/manual/html/UG-06_Network_0070.html',
  },
  {
    name: '尼康', model: 'Z5II', filename: 'ROOT.PEM',
    importSteps: '在网络菜单打开「连接到 FTP 服务器」，进入「选项」下的「管理根证书」，选择导入。新证书可能覆盖机内原有证书。',
    settings: '在网络配置文件中选择 FTPS，将 PASV 模式设为 ON。使用用户名和密码登录，目标选主文件夹。',
    source: 'https://onlinemanual.nikonimglib.com/z5IIc/zh-cn-prc/nwm_connect_to_ftp_server_390.html',
    caveat: '部分型号（如 Z9）的手册未列入对公网或第三方 FTP 服务的支持，请在拍摄前用现场网络试传。',
    caveatSource: 'https://onlinemanual.nikonimglib.com/z9/zh-cn-prc/ftp_servers_connecting_via_ethernet_or_wlan_guid-b94dbc91-3fd0-68a8-eedb-dc6c0d6f7736_55.html',
  },
]

// Reject API error documents and unexpected PEM bundles. If a CA rollover occurs
// while a photographer has the page open, don't silently save a different root.
export async function checkedRoot(pem, expected) {
  const match = /^-----BEGIN CERTIFICATE-----\s+([A-Za-z0-9+/=\s]+)\s+-----END CERTIFICATE-----$/.exec(pem.trim())
  if (!match || !/^[A-F0-9]{64}$/.test(expected)) throw new Error('服务未返回有效的根证书或指纹，请联系管理员。')
  if (!globalThis.crypto?.subtle) throw new Error('请通过 HTTPS 打开此页面，以便核对根证书指纹。')
  const der = Uint8Array.from(atob(match[1]), c => c.charCodeAt(0))
  const hash = await crypto.subtle.digest('SHA-256', der)
  const fingerprint = Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, '0')).join('').toUpperCase()
  if (fingerprint !== expected) throw new Error('根证书与当前页面的指纹不一致。请先保存相机密码，再刷新页面重新下载。')
  return new Blob([pem], { type: 'application/x-pem-file' })
}

export async function downloadRoot(filename, fingerprint) {
  const response = await fetch('/api/v1/certificates/' + filename, { cache: 'no-store', credentials: 'same-origin' })
  if (!response.ok) {
    const error = new Error('暂时无法下载根证书，请联系管理员检查 FTPS 证书。')
    error.status = response.status
    throw error
  }
  const blob = await checkedRoot(await response.text(), fingerprint)
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download = filename
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 30000)
}
