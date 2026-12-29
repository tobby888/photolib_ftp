# PhotolibFTP 相机直传

首次上线请查看[生产部署手册](DEPLOYMENT.md)，按顺序配置 IdP、主站、MySQL、Caddy、systemd 和证书权限，再从外网验证相机上传。

摄影师通过 PhotolibIdp 登录管理台，创建一个个人 FTP 账号并选择正在进行的选题。相机通过显式 FTPS 推送原件。Go 服务先持久化，再向 PhotoLib 申请上传票据，直传主站存储并提交处理。**相机显示传输成功代表服务已接收，管理台显示「已入库」才代表主站完成处理。** 活动结束前请确认上传记录，再清理存储卡。

## 摄影师现场设置

1. 登录管理台，在「相机直传」选一个进行中的选题。自定 3–32 位用户名，首位为英文字母或数字，后续还可用 `_`、`-`。用户名不区分大小写。每个 IdP 成员最多一个账号，可改绑、重置密码或撤销。
2. 创建或重置时，抄下系统生成的 **10 位随机密码**。字符集为小写字母和数字，已去除易混淆字符。关闭弹窗后无法再次查询。重置后请更新相机里的密码。
3. 在手机或电脑打开「相机连接指南」，按品牌下载根证书。**先确认页面的根名称和指纹**。将文件复制到存储卡根目录，不要放进 DCIM，不要让浏览器改名为 `(1)` 或追加 `.txt`。相机导入操作因型号、固件和卡槽选择而异。

| 品牌与手册 | 下载文件名 | 常见导入路径 |
| --- | --- | --- |
| [索尼 α1 II](https://helpguide.sony.net/di/ftp_2440/v1/zh-cn/contents/root_certificate.html) | `cacert.pem` | 插槽 1 → 网络选项 → 导入根证书 → FTP 功能 |
| [佳能 EOS R3](https://cam.start.canon/zh/C010/manual/html/UG-06_Network_0070.html) | `ROOT.PEM` | 选播放用卡 → 连接选项设置 → FTP 传输设置 → 设定根证书 → 从卡加载 |
| [尼康 Z5II](https://onlinemanual.nikonimglib.com/z5IIc/zh-cn-prc/nwm_connect_to_ftp_server_390.html) | `ROOT.PEM` | 网络 → 连接到 FTP 服务器 → 选项 → 管理根证书 → 导入根证书。部分机型会覆盖原根证书 |

4. 在服务器配置中输入管理台列出的**域名**（不加协议和路径，避免改填 IP）、端口 `21`、FTP 用户名与刚生成的密码。选择 **显式 FTPS / FTPES**，开启安全协议、服务器证书验证和被动模式（PASV），目标目录选主目录 `/`。索尼的根证书错误处理选择「不连接」。使用相机自动创建的子目录时，选题仍由当前账号绑定决定。服务只接收照片，不提供相册下载、SFTP 或隐式 FTPS。
5. 校准相机日期和时钟，试传一张照片，到「上传记录」确认已入库及选题。仅接收公共照片的选题会自动记为公共照片，不计个人被引或工时。已接收文件保留传输开始时的选题，改绑对下一次上传生效。**信任链保持不变时，服务器常规续期通常无需重新导入根证书。** 更换信任链、重置网络设置或验证报错时，核对时间、域名、证书状态和指纹，必要时重新导入。

部分相机不支持所有网络环境，例如 [尼康部分 Z9 固件的官方限制](https://onlinemanual.nikonimglib.com/z9/zh-cn-prc/ftp_servers_connecting_via_ethernet_or_wlan_guid-b94dbc91-3fd0-68a8-eedb-dc6c0d6f7736_55.html)。请按实际机身和现场网络试传。协议客户端测试不能替代真机测试。

## 单文件构建

Go 1.26，Node.js 22.12+ 或 24，npm。Linux 上在仓库根目录执行

```sh
sh build.sh
# 在其他平台交叉构建 Linux x86-64 时
GOOS=linux GOARCH=amd64 sh build.sh photolib-ftp-linux-amd64
```

Windows PowerShell 可执行

```powershell
npm --prefix frontend ci
npm --prefix frontend run build
$env:CGO_ENABLED='0'
go build -trimpath -o photolib-ftp.exe .
```

`go:embed` 将 Svelte 静态文件、MySQL 建表脚本和固定指纹的公开根证书打入二进制。生产服务器只需复制可执行文件，配置从环境变量或工作目录下的 `.env` 读取。环境变量优先。运行时不需要 Node、Go 或额外的前端目录。MySQL、可写暂存空间、Caddy 和私钥属于外部运行环境。**绝不将私钥放进源码、静态资源或二进制。**

## 主站与认证中心

1. 同时部署带相机接入和 LibRaw 组件的 PhotoLib。使用 `openssl rand -hex 32` 生成独立随机令牌，在主站和本服务设置同一个 `PHOTOLIB_FTP_TOKEN`。主站留空时拒绝相机接入，短于 32 字符的配置会导致启动失败。此令牌可代表已同步的成员调用上传接口，请仅在两端保存。建议在主站反代限制 `/api/v1/ftp/*` 只允许 FTP 服务来源，避免记录鉴权请求头和完整签名地址。
2. 在 PhotolibIdp 的「应用注册与准入」新建 `photolib-ftp`，允许的回调地址精确填写 `https://ftp.photowarehouse.cn/auth/callback`。建议限制为需要直传的成员。将生成的客户端 ID、密钥和认证中心地址填入 `IDP_CLIENT_ID`、`IDP_CLIENT_SECRET`、`IDP_PUBLIC_URL`。登录走 IdP 授权码和 PKCE，管理台会话为 8 小时，服务重启后需重新登录网页。相机凭据独立存在 MySQL。IdP 管理员可查看证书状态，成员可查看本人的审计和上传记录。
3. 在 IdP 中给 **PhotoLib 主站应用** 下发学号。主站同步该 IdP 成员后，授予其权限组 `PROJECT_OPEN_UPLOAD`，校区范围账号还需分配可用校区。未登记学号时先在主站「开放项目上传」补录。主站以 IdP 的不可变用户 ID 对应 `app_user.idp_sub`，重新校验启用状态、权限和选题。FTP 不存主站数据库凭据。
4. `PHOTOLIB_BASE_URL` 只填源地址，不含 `/api/v1`。同机部署可用 `http://127.0.0.1:8080`，另填 `PHOTOLIB_PUBLIC_URL=https://photowarehouse.cn` 用于网页跳转。非回环地址使用 HTTPS。FTP 服务器须能访问 IdP、主站和签名 PUT 地址。主站使用本地存储时，`LOCAL_STORAGE_PUBLIC_BASE_URL` 须从 FTP 进程可达。使用私有 OSS 时沿用主站直传配置，无需在 FTP 配置 OSS 密钥。

## MySQL 8 与服务配置

以下示例为 Linux 单实例部署。先在 MySQL 中创建独立库和本机账号，替换密码示例。不要复用主站账号。

```sql
CREATE DATABASE photolib_ftp CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE USER 'photolib_ftp'@'127.0.0.1' IDENTIFIED BY 'CHANGE_THIS_TO_A_RANDOM_SECRET';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE ON photolib_ftp.* TO 'photolib_ftp'@'127.0.0.1';
```

第一次启动自动创建 `ftp_account`、`ftp_upload`、`ftp_audit`，建表使用 `IF NOT EXISTS`。账号仅存 bcrypt 密码哈希。审计包含登录、账号变化、相机连接、接收和入库结果。建议定期备份数据库，并对审计与暂存目录实行最小权限及本单位的保留策略。多台 FTP 实例不能各自使用独立的暂存盘争抢同一个队列。

首次安装时从解压目录执行。生产程序使用 `/opt/photolib-ftp-install/photolib-ftp-linux-amd64`，已在这个目录解压也可执行。升级或从旧版服务切换时保留已有账号及环境文件，参见[部署手册](DEPLOYMENT.md)第 10、13 节。

```sh
sudo useradd --system --user-group --home-dir /var/lib/photolib-ftp --shell /usr/sbin/nologin photolib-ftp
app=/opt/photolib-ftp-install/photolib-ftp-linux-amd64
sudo install -d -o root -g root -m 0755 "$app"
if ! test photolib-ftp -ef "$app/photolib-ftp"
then
  sudo install -o root -g root -m 0755 photolib-ftp "$app/photolib-ftp"
else
  sudo chown root:root "$app/photolib-ftp"
  sudo chmod 0755 "$app/photolib-ftp"
fi
sudo -u photolib-ftp test -x "$app/photolib-ftp" && echo '服务账号可执行程序'
config=/opt/photolib-ftp-install/.env
if sudo test -f "$config"
then
  sudo chmod 0600 "$config"
elif sudo test -f /etc/photolib-ftp/.env
then
  config=/etc/photolib-ftp/.env
  sudo chmod 0600 "$config"
elif sudo test -f "$app/.env"
then
  config="$app/.env"
  sudo chown root:photolib-ftp "$config"
  sudo chmod 0640 "$config"
else
  sudo install -o root -g root -m 0600 .env.example "$config"
fi
sudoedit "$config"
sudo install -m 0644 deploy/photolib-ftp.service /etc/systemd/system/
```

完整变量见 [示例配置](.env.example)。下列地址假设 Web、FTPS 共用一个域名。按实际部署替换域名、IdP 和凭据，并同步修改 Caddyfile 和证书授权单元。

```dotenv
FTP_HTTP_ADDR=127.0.0.1:8093
FTP_PUBLIC_URL=https://ftp.photowarehouse.cn
IDP_PUBLIC_URL=https://idp.example.com
IDP_CLIENT_ID=photolib-ftp
IDP_CLIENT_SECRET=
PHOTOLIB_BASE_URL=http://127.0.0.1:8080
PHOTOLIB_PUBLIC_URL=https://photowarehouse.cn
PHOTOLIB_FTP_TOKEN=
FTP_DB_DSN='photolib_ftp:CHANGE_THIS_TO_A_RANDOM_SECRET@tcp(127.0.0.1:3306)/photolib_ftp'
FTP_SPOOL_DIR=/var/lib/photolib-ftp/spool
FTP_MAX_FILE_MB=100
FTP_MAX_SPOOL_MB=10240
FTP_MIN_FREE_MB=1024
FTP_MAX_CLIENTS=128
FTP_MAX_UPLOADS=16
FTP_UPLOAD_WAIT=15s
FTP_FORWARD_WORKERS=2
FTP_LISTEN_ADDR=0.0.0.0:21
FTP_PUBLIC_HOST=ftp.photowarehouse.cn
FTP_PUBLIC_PORT=21
FTP_PASSIVE_MIN=50000
FTP_PASSIVE_MAX=50049
FTP_PASSIVE_IP=
FTP_TLS_REQUIRED=true
FTP_TLS_DOMAIN=ftp.photowarehouse.cn
FTP_TLS_CADDY_STORAGE=/var/lib/caddy/.local/share/caddy
FTP_TLS_CERT_FILE=
FTP_TLS_KEY_FILE=
FTP_TLS_RELOAD_INTERVAL=1m
```

默认强制控制和数据通道加密，TLS 最低 1.2。只有在隔离网络明确配置 `FTP_TLS_REQUIRED=false` 才允许明文。此时若保留证书配置，支持两种模式，已使用 AUTH TLS 的连接仍需加密数据，且没有有效证书时拒绝降级登录。仅在该开关为 false 且四项证书设置全部留空时，服务才完全关闭 TLS。**生产请保留 true。**


## Caddy 申请证书与 HTTPS

使用已经启用 systemd 服务的 Caddy 2，以下配置在 2.11.9 校验。域名的 A 记录指向公网入口。仅当各端口在 IPv6 上也可达时发布 AAAA。先开放 80、443，保证 Caddy 数据目录持久化。将 [Caddyfile](deploy/Caddyfile) 的站点块合并到现有 `/etc/caddy/Caddyfile`，替换为真实域名。

```caddyfile
ftp.photowarehouse.cn {
	tls {
		key_type rsa2048
		issuer acme {
			dir https://acme-v02.api.letsencrypt.org/directory
			preferred_chains {
				root_common_name "ISRG Root X1"
			}
		}
	}

	encode zstd gzip
	reverse_proxy 127.0.0.1:8093 {
		header_up X-Real-IP {remote_host}
	}
}
```

```sh
sudo caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
sudo systemctl reload caddy
sudo journalctl -u caddy -n 60 --no-pager
```

[Caddy 自动 HTTPS](https://caddyserver.com/docs/automatic-https) 负责首次签发和续期，不需要 Certbot。这里只配置一个生产 ACME 签发端点，固定 Let's Encrypt，密钥类型为 RSA 2048。按 [Caddy TLS 文档](https://caddyserver.com/docs/caddyfile/directives/tls) 指定优先使用 ISRG Root X1。链偏好取决于 CA 实际提供的可用链，**发给相机的根以 Go 服务验证出的路径为准**。不要给这个站点追加其他签发方。仅 HTTP 请求经过反向代理，21 和被动端口由 Go 直接监听。

## 证书只读授权与热更新

生产示例使用 Caddy 本地文件存储。第一次成功签发后执行以下命令，假设 Caddy 由 `caddy` 用户运行，文件系统支持 POSIX ACL。路径中的域名、数据目录和 [授权服务](deploy/photolib-ftp-cert-acl.service) 内的对应值必须一致。

```sh
sudo apt-get install acl
store=/var/lib/caddy/.local/share/caddy
issuer="$store/certificates/acme-v02.api.letsencrypt.org-directory"
domain=ftp.photowarehouse.cn
sudo setfacl -m u:photolib-ftp:--x /var/lib/caddy /var/lib/caddy/.local /var/lib/caddy/.local/share \
  "$store" "$store/certificates" "$issuer" "$issuer/$domain"
sudo install -m 0644 deploy/photolib-ftp-cert-acl.service deploy/photolib-ftp-cert-acl.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now photolib-ftp-cert-acl.timer
sudo systemctl start photolib-ftp-cert-acl.service
sudo -u photolib-ftp test -r "$issuer/$domain/$domain.crt"
sudo -u photolib-ftp test -r "$issuer/$domain/$domain.key"
sudo getfacl "$issuer/$domain/$domain.key"
```

目录仅授予穿越权限，不给列目录、修改或递归读取权限。Caddy 用户执行的 [定时器](deploy/photolib-ftp-cert-acl.timer) 每分钟对**该域名的两个文件**恢复只读 ACL，覆盖续期替换文件导致 ACL 丢失的情形。不把 FTP 进程加入 Caddy 组。保留其他站点目录的私有权限，不给 ACME 账号密钥授权。若迁移或重建目录，请重做目录授权。可用 `sudo -u photolib-ftp test ! -r "$store"` 检查存储根目录不可列举。

也可以显式填写下列两个文件，优先级高于 Caddy 自动定位。适用于同一份证书通过受限挂载提供，或使用自定义存储布局的场合。不要将私钥与链合并。确保更新程序同时维护两份文件的权限，先写临时文件再替换。

```dotenv
FTP_TLS_DOMAIN=ftp.photowarehouse.cn
FTP_TLS_CERT_FILE=/etc/photolib-camera-cert/fullchain.pem
FTP_TLS_KEY_FILE=/etc/photolib-camera-cert/privkey.pem
```

- 链文件依次包含域名证书和中间证书。私钥为对应的 PEM 文件，使用独占读取权限或专用只读组/ACL（例如 `0600` 或 `0640`）。文件须为普通文件，不能是符号链接。显式路径错误不会转到其他来源。
- 默认启动时和每分钟重新校验一次，`FTP_TLS_RELOAD_INTERVAL` 范围 `1s` 到 `24h`。验证域名、密钥配对、有效期和完整链后原子切换。新握手使用新证书，已建立的上传继续。替换过程中两个文件不匹配时会记录错误并保留有效旧证书。旧证书到期或首次加载失败时拒绝新 TLS 握手，根证书下载返回 503。修复证书后自动恢复，无需重启。
- 管理员在「证书状态」查看来源、域名、签发机构、整条链的有效时间范围、剩余天数、最近检查和成功加载时间、错误提示。剩余不超过 14 天时显示临期提醒。通过 `journalctl -u photolib-ftp -u photolib-ftp-cert-acl.service` 核查。不要记录或粘贴私钥、令牌、相机密码和带签名的存储 URL。
- 根证书源自 [Let's Encrypt 官方证书目录](https://letsencrypt.org/certificates/)。[证书管理代码](certificates.go) 校验内嵌 ISRG Root X1、X2、Root YR、Root YE 的 DER SHA-256 指纹、CA 属性和自签名。仅当实际服务链能验证到对应的内嵌根时才允许下载，接口重新编码这张公开根。若 CA 引入新根，先核对官方证书和指纹、更新内嵌资源与测试后重新构建。

## systemd 和网络

[生产单元](deploy/photolib-ftp.service) 使用独立用户和 `CAP_NET_BIND_SERVICE` 监听低端口，持久状态目录权限为 `0700`。优先使用 `/opt/photolib-ftp-install/.env`（root:root 0600），也兼容 `/etc/photolib-ftp/.env` 或可执行文件同目录的 `.env`（root:photolib-ftp 0640）。保留一份有效配置即可。程序会主动读取工作目录的 `.env`，该文件存在时服务账号必须可读。

```ini
[Unit]
Description=PhotoLib camera uploads and Svelte console
After=network-online.target mysql.service caddy.service
Wants=network-online.target

[Service]
Type=simple
User=photolib-ftp
Group=photolib-ftp
StateDirectory=photolib-ftp
StateDirectoryMode=0700
WorkingDirectory=/opt/photolib-ftp-install/photolib-ftp-linux-amd64
Environment=FTP_SPOOL_DIR=/var/lib/photolib-ftp/spool
EnvironmentFile=-/opt/photolib-ftp-install/photolib-ftp-linux-amd64/.env
EnvironmentFile=-/etc/photolib-ftp/.env
EnvironmentFile=-/opt/photolib-ftp-install/.env
ExecStart=/opt/photolib-ftp-install/photolib-ftp-linux-amd64/photolib-ftp
Restart=on-failure
RestartSec=5s
TimeoutStopSec=60s
UMask=0077
NoNewPrivileges=yes
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
LimitCORE=0

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now photolib-ftp
sudo systemctl status photolib-ftp --no-pager
sudo journalctl -u photolib-ftp -n 50 --no-pager
```

防火墙、云安全组、NAT 转发三处使用相同的入站 TCP 端口。下表为默认值。

| 端口 | 目标 | 用途 |
| --- | --- | --- |
| 80、443 | Caddy | HTTP 跳转、域名验证和 HTTPS 管理台 |
| 21 | Go | 显式 FTPS 控制连接，`AUTH TLS` |
| 50000–50049 | Go | PASV、EPSV 数据连接，`PBSZ 0` 和 `PROT P` |

```sh
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw allow 21/tcp
sudo ufw allow 50000:50049/tcp
```

不对公网开放 8093 和 3306。有固定客户端网段时可进一步限制 FTPS 来源。NAT 下将 `FTP_PASSIVE_IP` 设为相机可达的公网 IPv4（例如 `203.0.113.10`，实际请替换）。被动范围内外逐端口同号映射，控制端口如另有映射，将 `FTP_PUBLIC_PORT` 设为外部端口。EPSV 沿用控制连接地址，PASV 需要正确的通告地址。控制和数据连接应从同一客户端 IP 到达同一实例。不要让仅代理网页的 CDN 或 FTP ALG 改写这些连接。能登录但传输超时，优先排查被动端口、IP、NAT 回环和安全组。主动模式已关闭。

## 上传、重试与审计

- 相机登录校验密码及 IdP 成员资格。每次 `STOR` 重读账号、密码版本和选题，提交时再次确认凭据。只写入随机命名的 `0600` 暂存文件。传输中计算原件 SHA-256，完成文件同步、队列与审计事务提交后才应答 226。不能以 FTP 路径读取主站相片或磁盘文件。不支持断点追加，断线后请重传整张。
- 两段消息队列各由本服务的 MySQL 保存，无需共享数据库权限。FTP 工作线程领取 `ftp_upload` 待办，向主站申请票据，再用签名 PUT 把原件流式传给 OSS。只有主站请求携带服务令牌和 IdP 用户标识。成功 PUT 后先保存 `photo_id`，再通知主站。此后若提交响应丢失，重试先查状态，仍在等待提交时只补发提交请求。相同 SHA-256 按顺序转发，符合主站复用条件的重传沿用原编号。
- 主站校验身份、选题和对象后，在同一事务中把照片置为 `PROCESSING` 并将编号写入 `photo_ftp_queue`（Flyway V96）。后台按处理能力从 OSS 拉取，核对格式和 SHA-256 后生成成品和预览。重启时、每 30 秒以及提交后都会唤醒消费者。FTP 收到主站 `AVAILABLE` 或 `ARCHIVED` 才标为已入库并删除本地暂存。备份或迁移时须同时保留 FTP 数据库与暂存目录。
- FTP 任务租约 6 分钟，进程异常退出后可重新领取。临时失败按单张从 5 秒退避到最长 15 分钟，最多尝试 12 次。连续临时故障时每个工作线程还会暂停 1～15 秒。进入处理后首次约 5 秒再查，后续按距接收时间满 1 分钟、5 分钟放慢至 15 秒、30 秒，最多等到接收后 24 小时。约 128 张处于 `SENDING` 时先处理状态查询、已上传的重试及过期租约，暂停新增转发。并行领取可能短时略超此数。
- 每小时清扫已失败超过 24 小时的源文件和残留孤儿。失败时查看「上传记录」及主站审计，核对文件格式、权限、选题和剩余空间，修复后从卡上重新发送。
- 相机 RAW 保留原始上传字节，主站使用 LibRaw 处理、libjpeg-turbo 按目标体积直接编码 JPEG，由成品生成 WebP 缩略图。网页和 FTP 服务都不进行 RAW 转码。接受 ARW、CR2、CR3、NEF、DNG、RAF 等扩展名，实际支持取决于相机型号与压缩模式。主站对超过 3200 万像素的适用 CFA 画面采用半宽半高解码。上限及可选解码器见主站 `backend/native/README.md`。主站按原件清理策略处理临时 RAW，**请另行保存原片**。

### 活动高峰容量

| 配置 | 默认值 | 范围与行为 |
| --- | --- | --- |
| `FTP_MAX_CLIENTS` | 128 | 1～512 个控制连接。登录最多同时校验 8 个，其余最多等 10 秒。 |
| `FTP_MAX_UPLOADS` | 16 | 1～128 张同时接收，含文件同步和入队。每个连接同时至多一个上传。 |
| `FTP_UPLOAD_WAIT` | 15s | 1s～30s。等待期间不打开文件或占用数据库连接，超时需重传。 |
| `FTP_FORWARD_WORKERS` | 2 | 1～8 个转发工作线程。提高前应检查出口带宽、主站处理速度和 MySQL 负载。 |
| `FTP_MIN_FREE_MB` | 1024 | 暂存盘额外保留的可用 MiB，0 关闭余量检查。独立于 10 GiB 队列限额。 |

FTP 不预报文件长度，每个接收任务按 `FTP_MAX_FILE_MB`（默认 100 MiB）预留，写完退回差额。默认 16 路最多预留 1,600 MiB，队列剩余不足一张上限时即使是小图也会拒收。暂存盘检查还会按所有在传照片的完整上限保守估算，其他进程仍可能消耗磁盘空间。活动前应按「相机数 × 每台连拍张数 × 平均文件大小」估计短时积压，再为在传预留、失败原件和系统数据留余量。

被动端口范围在 256 个以内时复用监听，仍要求控制和数据连接来源 IP 一致。同一个出口 IP 下尚未建立数据连接的 PASV/EPSV 各占一个端口。现场网络延迟大时应按同时建连数准备端口，并同步调整防火墙、云安全组和 NAT。范围更大时沿用每次传输独占监听，避免常驻过多端口。

## 部署后验收

从另一网络测试。先使用管理台「相机连接指南」下载根证书，以下命令假定文件名为 `cacert.pem`。`GET /api/v1/certificates/cacert.pem` 和 `GET /api/v1/certificates/ROOT.PEM` 需要登录，`GET /api/v1/certificates/status` 仅限管理员。核对文件中只有一个 PEM 证书、为自签 CA，然后比对管理台、[官方证书](https://letsencrypt.org/certificates/)和实际连接。ISRG Root X1 的 SHA-256 指纹去掉分隔符为 `96BCEC06264976F37460779ACF28C5A7CFE8A3C0AAE11A8FFCEE05C0BDDF08C6`。其他链请比对其对应根。

```sh
domain=ftp.photowarehouse.cn
openssl x509 -in cacert.pem -noout -subject -issuer -fingerprint -sha256 -ext basicConstraints
openssl s_client -starttls ftp -connect "$domain:21" -servername "$domain" \
  -verify_hostname "$domain" -verify_return_error -CAfile cacert.pem </dev/null
```

预期证书验证成功。再用已绑定测试选题的相机账号上传有权限使用的测试图片。用 `ftp://` 和 `--ssl-reqd` 发起显式 TLS，密码由 curl 提示输入。第一个命令优先 EPSV，第二个强制 PASV 并使用服务器通告的地址。

```sh
name=your_camera_account
curl --ssl-reqd --ftp-pasv --cacert cacert.pem --user "$name" -T DSC0001.JPG "ftp://$domain:21/"
curl --ssl-reqd --ftp-pasv --disable-epsv --no-ftp-skip-pasv-ip --cacert cacert.pem \
  --user "$name" -T DSC0002.CR2 "ftp://$domain:21/"
```

在管理台确认上传记录进入「已入库」，主站选题内有可下载的 JPEG、WebP 预览与正确摄影师。上线前用实际机身再测一次登录、连续发送、断网重发和换绑。续期后分别查看 443、21 的叶子证书序列号，等待 ACL 和加载周期完成后应一致。

```sh
openssl s_client -connect "$domain:443" -servername "$domain" </dev/null | openssl x509 -noout -serial -dates
openssl s_client -starttls ftp -connect "$domain:21" -servername "$domain" </dev/null | openssl x509 -noout -serial -dates
```

### 开发环境回归

```sh
sh build.sh
npm --prefix frontend test
(cd frontend && npx playwright install chromium && npm run test:browser)
go vet ./...
# 仅使用专门创建、空的 MySQL 8 测试库，库名必须以 _test 结尾
export FTP_TEST_DB_DSN='ftp_test:TEST_PASSWORD@tcp(127.0.0.1:3306)/photolib_ftp_test'
go test -race -count=1 ./...
# 可选的本地高峰测试，100 个同出口 FTPS 客户端各上传两份 4 MiB 测试数据
FTP_TEST_BURST=large go test -count=1 -v -run '^TestCameraBurst$' .
```

不提供 `FTP_TEST_DB_DSN` 会跳过 MySQL 集成测试。`-race` 需要本机 Go 支持及 C 编译器。证书测试在临时目录模拟签发与更换，不改生产文件。[协议测试](integration_test.go) 使用本地测试 CA、真实 MySQL、FTPS 客户端与模拟的 IdP/主站，覆盖明文拒绝、加密控制和数据、PASV/EPSV、上传期间换证、下载权限、账号与队列重试。[证书测试](certificates_test.go) 覆盖证书路径、错误链、过期和回退行为。浏览器测试使用模拟接口验证桌面和手机交互。

[高峰测试](burst_test.go) 在全部登录后同时发起上传，暂停转发直到所有文件已持久化，然后重建服务状态、从磁盘恢复用量，核对每个账号、文件名、字节数和 SHA-256。大场景需额外约 800 MiB 暂存空间，使用生产 bcrypt 成本。常规集成测试使用较小数据和较低测试密码成本。两者均使用本机回环、真实 MySQL 和模拟的 IdP、主站、对象存储，无法代表实际公网吞吐量。

此前的本机联调将 PhotolibIdp 测试实例、独立 Go 程序、主站 JAR、MySQL 和本地存储串联，使用隔离回环地址上显式开启的普通 FTP 验证了 DNG、CR2、JPEG 和重复上传。加密协议单独测试。未使用相机真机、生产 OSS 或公网 ACME 申请和续期。
