# PhotolibFTP 生产部署手册

从注册 IdP 应用到第一张 RAW 入库。适用于 Ubuntu 24.04 LTS x86-64、systemd、MySQL 8、Caddy 2 和单实例 PhotolibFTP。假设主站和 PhotolibIdp 已上线，FTP 与主站同机。下文按 Bash 编写，除注明“本地电脑”或“外网测试机”外，命令均在服务器执行。一次只执行一段，验收通过后再继续。

> **只新增一个 Go 服务。** 它同时托管 Svelte 管理台和相机连接。现有 PhotolibMail 无需修改。Caddy 管理 HTTPS 与证书，Go 处理显式 FTPS 的控制和数据连接。无需安装 vsftpd、Certbot、Node.js 或 Go。

## 01　部署前核对

| 项目 | 本文示例 | 如何确定实际值 |
| --- | --- | --- |
| FTP 管理台和相机主机 | `ftp.photowarehouse.cn` | 在 DNS 新增 A 记录，指向这台服务器的公网 IPv4 |
| IdP 登录站 | `https://auth.example.com` | **必须替换**，沿用主站现有 `IDP_PUBLIC_URL`，不带路径 |
| 主站网页 | `https://photowarehouse.cn` | 用户浏览器可打开的主站源地址 |
| FTP 调用主站 | `http://127.0.0.1:8080` | 主站本机监听地址，不加 `/api/v1` |
| 管理台上游 | `127.0.0.1:8093` | 只允许同机 Caddy 反代 |
| 主站进程与目录 | `photolib.service`、`/opt/photolib` | 读取现有 systemd 设置后再操作 |
| Caddy 用户与存储 | `caddy`、`/var/lib/caddy/.local/share/caddy` | [官方 systemd 服务的默认布局](https://caddyserver.com/docs/running) |
| FTP 程序与工作目录 | `/opt/photolib-ftp-install/photolib-ftp-linux-amd64` | 程序名 `photolib-ftp`，确保服务账号有目录穿越和程序执行权限 |
| FTP 数据与凭据 | `/var/lib/photolib-ftp/spool`、`/opt/photolib-ftp-install/.env` | 暂存盘持久化，环境文件 root 所有、0600 |

```bash
uname -m
sudo systemctl show photolib -p FragmentPath -p WorkingDirectory -p User -p Group
sudo systemctl show caddy -p User -p Group -p FragmentPath
sudo systemctl is-active photolib photolib-idp mysql caddy
sudo ss -ltnp | grep -E ':(21|80|443|8080|8090|8093|500[0-4][0-9])\b' || true
curl -fsS http://127.0.0.1:8080/api/v1/actuator/health
df -h /var/lib
timedatectl status
```

预期架构为 `x86_64`，主站健康检查返回 `UP`。如果原有服务用其他单元名、目录或端口，后续命令一起替换。21、8093 和拟选被动端口不应被其他服务占用。建议为默认 10 GiB 暂存限额之外的数据库、工作文件和日志留足空间。若 IdP、MySQL 或主站在另一台机器，相应的本机检查移到那台机器。

**跨机部署的区别**　将 `PHOTOLIB_BASE_URL` 改为主站可达的 HTTPS 源地址，主站反代按 FTP 服务器的实际来源放行专用接口。MySQL 建议同机，跨主机需私网和受验证的 TLS 连接。FTP 必须能访问 IdP 公网地址、主站和主站返回的存储签名地址。若在内网无法回访公网域名，使用内网 DNS 解析到对应服务，保持 HTTPS 主机名一致。

## 02　上传部署包并校验

在 Windows 本地 PowerShell 运行。按本机目录调整路径并替换 SSH 目标。第一次接入时同时带上支持相机接口和 LibRaw 的新主站 JAR。主站已升级可省略最后一条 scp。

```powershell
Set-Location "$HOME\Desktop\P\photolib_ftp"
$target = 'deploy@YOUR_SERVER'
ssh $target 'mkdir -p "$HOME/photolib-ftp-install"'
scp .\release\photolib-ftp-linux-amd64.tar.gz .\release\SHA256SUMS "${target}:photolib-ftp-install/"
scp ..\PhotoLib\backend\target\photolib-backend-0.1.0-SNAPSHOT.jar "${target}:photolib-ftp-install/"
```

登录服务器后运行。校验清单只选本次上传的文件，任一校验不通过都先停止。压缩包不含主站 JAR 或任何生产密钥。

```bash
cd "$HOME/photolib-ftp-install"
grep ' \*photolib-ftp-linux-amd64.tar.gz$' SHA256SUMS | sha256sum -c -
if test -f photolib-backend-0.1.0-SNAPSHOT.jar
then
  grep ' \*photolib-backend-0.1.0-SNAPSHOT.jar$' SHA256SUMS | sha256sum -c -
fi
tar -xzf photolib-ftp-linux-amd64.tar.gz
cd photolib-ftp-linux-amd64
grep ' \*photolib-ftp$' ../SHA256SUMS | sha256sum -c -
ls -l deploy
```

上面的 `$HOME/photolib-ftp-install/photolib-ftp-linux-amd64` 是上传后的临时解压目录。首次安装从该目录执行下文，第 06 节会把程序安装到 `/opt/photolib-ftp-install/photolib-ftp-linux-amd64`。如果已经将部署包解压到这个 /opt 目录，直接在其中操作即可，主站 JAR 路径按实际位置调整。后续升级请先解压到新的临时目录，按第 13 节替换程序。

## 03　DNS、防火墙和云安全组

先确认域名直达服务器，避免只支持 HTTP 的 CDN 或代理。示例 FTP 监听 IPv4，请勿为该域名发布不可达的 AAAA 记录。云安全组、主机防火墙和路由器端口映射都要配置。

| 入站 TCP | 对应进程 | 放行策略 |
| --- | --- | --- |
| 80、443 | Caddy | 域名验证、HTTPS 管理台和 HTTP 跳转 |
| 21 | photolib-ftp | 相机显式 FTPS，能确定来源时限制到摄影师网段 |
| 50000–50049 | photolib-ftp | PASV/EPSV 数据通道，与 21 使用一致的来源范围 |
| 8093、3306、8080、8090、8092 | 各本机服务 | 不在公网安全组开放 |

```bash
sudo apt-get update
sudo apt-get install -y acl ca-certificates curl openssl dnsutils
dig +short A ftp.photowarehouse.cn
dig +short AAAA ftp.photowarehouse.cn
```

若使用 UFW，先看已有规则和 SSH 管理端口，仅按需添加以下规则。不要在远程会话中直接重置防火墙。安全组里被动范围通常写作 `50000/50049` 或 `50000-50049`，以平台界面为准。

```bash
sudo ufw status verbose
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw allow 21/tcp
sudo ufw allow 50000:50049/tcp
```

使用 NAT 或云弹性公网 IP 时，将 `FTP_PASSIVE_IP` 填为公网 IPv4。被动端口逐个同号映射。控制端口映射到其他外部端口时同步修改 `FTP_PUBLIC_PORT` 和相机端口。PASV 用服务通告的地址，EPSV 沿用控制连接地址。控制和数据连接须由同一客户端 IP 到达同一 Go 实例，不要用 FTP ALG 改写连接。默认 50 个被动端口按需打开，启用后可复用至进程停止。同一个出口 IP 同时等待建立的数据连接仍各需一个端口，活动现场请将网络延迟和同时建连数纳入测试。

## 04　注册 IdP 应用并授予主站权限

### 在 PhotolibIdp 注册 FTP

用 IdP 管理员登录，进入「应用注册与准入 → 注册新应用」。已有同名应用就核对配置，保留现有密钥。

| 表单项 | 填写内容 |
| --- | --- |
| 应用名称 | `PhotolibFTP` |
| Client ID | 推荐手填 `photolib-ftp`。留空会自动生成，创建后不可编辑 |
| 应用主页 | `https://ftp.photowarehouse.cn` |
| 回调 URL | `https://ftp.photowarehouse.cn/auth/callback`，精确匹配，末尾无斜杠 |
| 登录准入 | 推荐「仅允许管理员和下方勾选的账号登录」，勾选摄影师和测试成员 |
| 附加用户信息 | FTP 只使用基础身份，无需邮件权限或额外字段 |

点击「注册并生成密钥」。把实际 Client ID 和仅显示一次的 Client Secret 保存在密码管理器中，稍后写入 FTP 的 `IDP_CLIENT_ID` 和 `IDP_CLIENT_SECRET`。注册应用无需重启 IdP。不要把 FTP 的新密钥写进原有主站或邮件应用。

### 为摄影师配置 PhotoLib

1. 在 IdP 的 **PhotoLib 主站应用** 中打开「配置与权限」，确认该成员也能登录主站，允许主站读取学号。需要自助补录学号时授予对应权限。保留主站原回调和密钥。
2. 在主站管理员面板打开「成员与权限 → 成员列表 → 立即同步」。确认成员为启用状态，已完成必须的改密和两步验证设置。
3. 在「权限管理 → 权限组」授予「向开放的项目上传图片和申报工时」即 `PROJECT_OPEN_UPLOAD`。在「成员授权」选择成员，分配该权限组和可用校区，保存授权。
4. 摄影师登录主站，打开「工作空间 → 开放项目上传」。确认能看到至少一个进行中的测试选题，个人照片需有效学号。仅接收公共照片的选题自动按公共身份入库。
5. FTP 证书状态页要求 **IdP 管理员** 身份。普通成员能看到连接指南和根证书下载。

## 05　主站启用相机接口

**只生成一次共享令牌，主站与 FTP 两端使用完全相同的值。** 推荐在密码管理器中生成 64 个随机十六进制字符。也可在无录屏的私有终端执行下列命令，将结果安全保存。已有可用令牌时沿用，切勿单边轮换。

```bash
openssl rand -hex 32
```

主站默认读取工作目录 `/opt/photolib/.env`，以实际启动配置为准。先备份现有 JAR 和环境文件。下面将备份放在 root 专属目录中，并打印其位置。已有持续部署系统时通过原发布流程更新 JAR，跳过手工替换。

```bash
backup=$(sudo mktemp -d /var/backups/photolib-camera.XXXXXXXX)
echo "$backup"
sudo cp -p /opt/photolib/photolib.jar "$backup/photolib.jar"
sudo cp -p /opt/photolib/.env "$backup/photolib.env"
sudoedit /opt/photolib/.env
```

新增或更新这一个配置项，保留数据库、IdP、OSS 等其他配置。主站采用 Spring properties 格式，令牌值**不加引号**。如果单元直接设置了同名环境变量，也要核对它的优先级。

```dotenv
PHOTOLIB_FTP_TOKEN=替换为上面保存的64位十六进制值
```

若需要更新主站，先安排维护窗口并按现有策略备份数据库。以下命令适用于主站以 `photolib` 组运行、JAR 为普通文件的部署。若已升级且只修改过主站环境文件，只需执行 `sudo systemctl restart photolib`。若 JAR 和环境都已就绪，则只做健康检查。

```bash
sudo install -o root -g photolib -m 0640 ../photolib-backend-0.1.0-SNAPSHOT.jar /opt/photolib/photolib.jar.next
sudo mv -T /opt/photolib/photolib.jar.next /opt/photolib/photolib.jar
sudo systemctl restart photolib
sudo systemctl status photolib --no-pager
```

```bash
curl --retry 12 --retry-connrefused --retry-delay 3 -fsS http://127.0.0.1:8080/api/v1/actuator/health
```

检查 `UP` 后继续。主站令牌留空会禁用接入，少于 32 字符会导致启动失败。同机时建议在主站公网反代屏蔽 `/api/v1/ftp/*`，让 Go 仅通过回环访问。若主站由 Caddy 直接反代，可在已有主站块中、普通 `reverse_proxy` 之前加一行 `respond /api/v1/ftp/* 404`。已有 `route` 或 `handle` 分组时放在匹配的代理前并验证路由。跨机时不要封锁 FTP 的唯一访问路径。

## 06　创建 MySQL 库和 Linux 服务账号

使用现有 MySQL 8 即可。给 FTP 单独建库、建账号，限制从本机 TCP 登录。使用有建库权限的管理员连接，以下为本机 socket 管理员示例。若走密码登录，使用 `mysql -u root -p` 交互输入密码。

```bash
sudo env MYSQL_HISTFILE=/dev/null mysql
```

在 MySQL 控制台执行。请先把密码占位符换成独立强随机密码，可使用密码管理器生成 32 位以上的大小写字母、数字和符号组合。使用 `-` 或 `_` 作为符号可简化 DSN 配置。已有同名数据库或用户请先检查归属和授权，切勿删除重建。

```sql
SELECT VERSION();
CREATE DATABASE photolib_ftp CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE USER 'photolib_ftp'@'127.0.0.1' IDENTIFIED BY 'REPLACE_WITH_DB_PASSWORD';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE ON photolib_ftp.* TO 'photolib_ftp'@'127.0.0.1';
SHOW GRANTS FOR 'photolib_ftp'@'127.0.0.1';
EXIT;
```

返回 Bash，验证实际 TCP 登录并创建系统用户。数据库用户 `photolib_ftp` 用下划线，系统用户 `photolib-ftp` 用连字符。首次启动程序会自行建表。

```bash
mysql -h 127.0.0.1 -P 3306 -u photolib_ftp -p photolib_ftp -e 'SELECT CURRENT_USER(), DATABASE()'
if ! id photolib-ftp >/dev/null 2>&1
then
  sudo useradd --system --user-group --home-dir /var/lib/photolib-ftp --shell /usr/sbin/nologin photolib-ftp
fi
id photolib-ftp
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
```

## 07　填写 FTP 生产环境文件

文件名为 `.env`，含前导点。默认放在解压目录的上一级 `/opt/photolib-ftp-install/.env`（root:root 0600），由 systemd 读取。也兼容 `/etc/photolib-ftp/.env`（root:root 0600）或 `/opt/photolib-ftp-install/photolib-ftp-linux-amd64/.env`（root:photolib-ftp 0640）。保留一份有效配置即可。systemd 在加载时允许任一路径缺失，同名设置按安装目录上一级、/etc、程序工作目录的顺序优先取值。Go 还会主动读取工作目录的 `.env`，该文件存在时服务账号必须可读。以下为同机部署模板，所有 `REPLACE_` 字段和 `auth.example.com` 均需替换，NAT 下还要填写 `FTP_PASSIVE_IP`。环境文件中直接写实际值，不要放 `$(...)`、`export` 或依赖变量展开。

```dotenv
FTP_HTTP_ADDR=127.0.0.1:8093
FTP_PUBLIC_URL=https://ftp.photowarehouse.cn

IDP_PUBLIC_URL=https://auth.example.com
IDP_CLIENT_ID=photolib-ftp
IDP_CLIENT_SECRET=REPLACE_WITH_IDP_CLIENT_SECRET

PHOTOLIB_BASE_URL=http://127.0.0.1:8080
PHOTOLIB_PUBLIC_URL=https://photowarehouse.cn
PHOTOLIB_FTP_TOKEN=REPLACE_WITH_SAME_TOKEN_AS_MAIN

FTP_DB_DSN='photolib_ftp:REPLACE_WITH_DB_PASSWORD@tcp(127.0.0.1:3306)/photolib_ftp'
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

| 哪个凭据 | 来自哪里 | 写在哪里 |
| --- | --- | --- |
| IDP_CLIENT_SECRET | IdP 为 FTP 应用签发 | 仅 FTP 环境文件。至少 16 字符 |
| PHOTOLIB_FTP_TOKEN | 第 05 步生成 | 主站与 FTP 两端一致，不与 IdP 密钥复用 |
| FTP_DB_DSN 中的密码 | 第 06 步创建的数据库用户 | 仅 FTP 环境文件 |
| 相机用户名与密码 | 摄影师登录后自行创建账号 | 仅录入相机，密码在网页创建或重置时展示一次 |

`FTP_PUBLIC_URL`、`FTP_PUBLIC_HOST`、`FTP_TLS_DOMAIN`、Caddy 站点名和 IdP 回调使用同一个域名。`FTP_PUBLIC_HOST` 与 `FTP_TLS_DOMAIN` 不写协议和端口。主站限制小于 100 MiB 时同步下调 `FTP_MAX_FILE_MB`。设置完只核对文件权限与未替换项，不打印秘密。

```bash
config=/opt/photolib-ftp-install/.env
if ! sudo test -f "$config"
then
  config=/etc/photolib-ftp/.env
fi
if ! sudo test -f "$config"
then
  config=/opt/photolib-ftp-install/photolib-ftp-linux-amd64/.env
fi
sudo stat -c '%U:%G %a %n' "$config"
sudo awk -F= '/^[A-Z_]+=/ && /REPLACE_|auth\.example\.com|idp\.example\.com|replace-me/ {print "需要替换", $1}' "$config"
```

按上文核对对应文件权限，最后一条命令应无输出。系统服务的环境变量优先于工作目录里的 `.env`。不要把密钥写进可公开读取的 unit，或把完整环境、回调 URL 查询串、Cookie 和签名上传链接贴进日志或工单。

## 08　配置 Caddy 与首次签发

### 已有 Caddy 的服务器

先运行 `caddy version` 和 `sudo systemctl is-active caddy`。已安装且正常使用 Caddyfile 的服务器跳过下一段安装。以下以 [Caddy 官方服务](https://caddyserver.com/docs/running) 和本地文件存储为例。已有主站、IdP、Mail 的站点块全部保留。

### 仅在未安装 Caddy 时执行

按照 [Caddy 官方安装说明](https://caddyserver.com/docs/install) 使用稳定版仓库。安装前确认其他 Web 服务器未占用 80、443。若已由其他程序监听，先安排切换，避免影响已有网站。

```bash
sudo apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl gnupg
curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/gpg.key | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt | sudo tee /etc/apt/sources.list.d/caddy-stable.list
sudo chmod 0644 /usr/share/keyrings/caddy-stable-archive-keyring.gpg /etc/apt/sources.list.d/caddy-stable.list
sudo apt-get update
sudo apt-get install -y caddy
sudo systemctl enable --now caddy
caddy version
```

### 新增 FTP 站点

以下使用独立片段，避免改写其他站点。若主配置已有 `import sites-enabled/*`，无需再写单独的 import。若已经有相同域名的站点，先合并配置，避免重复定义。备份放在导入目录外。

```bash
sudo cp -a /etc/caddy/Caddyfile "/etc/caddy/Caddyfile.before-ftp.$(date +%Y%m%d-%H%M%S)"
sudo install -d -m 0755 /etc/caddy/sites-enabled
sudo install -m 0644 deploy/Caddyfile /etc/caddy/sites-enabled/photolib-ftp.caddy
sudoedit /etc/caddy/Caddyfile
```

在主配置文件的最外层、已有站点块之后单独增加下列一行。若用其他域名，另用 `sudoedit /etc/caddy/sites-enabled/photolib-ftp.caddy` 修改站点块。

```caddyfile
import sites-enabled/photolib-ftp.caddy
```

[import 相对路径](https://caddyserver.com/docs/caddyfile/directives/import) 以当前配置文件所在目录为准。部署包中的 `deploy/Caddyfile` 内容如下，已按上面步骤导入时无需再粘贴。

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

只配置一个 Let's Encrypt 生产 ACME 签发端点，指定 RSA 2048，优先选 ISRG Root X1。具体链取决于 CA 提供的选择，参考 [Caddy TLS 指令](https://caddyserver.com/docs/caddyfile/directives/tls)。Caddy 通过[自动 HTTPS](https://caddyserver.com/docs/automatic-https) 申请并续期。**不要在 Caddy 的 HTTP 反代里添加 21 或被动端口。**

```bash
sudo caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile &&
  sudo systemctl reload caddy
sudo journalctl -u caddy --since '10 minutes ago' --no-pager
```

校验失败时先修复，不要重启 Caddy。模板在 Caddy 2.11.9 校验过。旧版本不识别语法时核对版本和插件，先在测试环境校验升级。证书颁发期间网页可能尚不可用，Go 服务启动前看到 HTTPS 502 属正常现象。

### 确认证书文件就绪

```bash
domain=ftp.photowarehouse.cn
store=/var/lib/caddy/.local/share/caddy
issuer="$store/certificates/acme-v02.api.letsencrypt.org-directory"
certdir="$issuer/$domain"
sudo test -s "$certdir/$domain.key" && echo '私钥文件已生成'
sudo openssl x509 -in "$certdir/$domain.crt" -noout -subject -issuer -dates -checkhost "$domain"
sudo openssl x509 -in "$certdir/$domain.crt" -noout -text | grep -E 'Public Key Algorithm|Public-Key:'
```

确认域名匹配、签发机构来自 Let's Encrypt、密钥为 RSA 2048。已有域名可能仍在使用历史证书。若文件缺失，检查 DNS、域名所有权验证、Caddy 用户和数据目录、已有通配符或旧签发机构。先解决证书来源，不要反复删除存储目录触发重签。

## 09　最小权限和自动续期

### 只允许穿越必需的目录

执行本节前确认上一步已签发证书。目录授权用 `--x`，只允许按已知路径访问，文件授权用 `r--`。不授予 FTP 进程列举其他域名、写入证书或读取 ACME 账号密钥的权限。不要递归 chmod，也不要把 FTP 用户加入 Caddy 组。

```bash
domain=ftp.photowarehouse.cn
store=/var/lib/caddy/.local/share/caddy
issuer="$store/certificates/acme-v02.api.letsencrypt.org-directory"
certdir="$issuer/$domain"
sudo setfacl -m u:photolib-ftp:--x /var/lib/caddy /var/lib/caddy/.local /var/lib/caddy/.local/share \
  "$store" "$store/certificates" "$issuer" "$certdir"
```

### 安装只授权两个文件的服务和定时器

`deploy/photolib-ftp-cert-acl.service` 以文件所有者 caddy 运行。**使用不同域名或数据目录时**，将该文件的 `ConditionPathExists`、`WorkingDirectory`、`ExecStart` 中的两个文件名及 `ReadWritePaths` 改为实际值，且同步调整上面的目录清单。下面展示完整内容。

```ini
[Unit]
Description=Allow PhotoLib FTP read access to only the camera site's renewed Caddy certificate
After=caddy.service
ConditionPathExists=/var/lib/caddy/.local/share/caddy/certificates/acme-v02.api.letsencrypt.org-directory/ftp.photowarehouse.cn/ftp.photowarehouse.cn.key

[Service]
Type=oneshot
User=caddy
Group=caddy
WorkingDirectory=/var/lib/caddy/.local/share/caddy/certificates/acme-v02.api.letsencrypt.org-directory/ftp.photowarehouse.cn
ExecStart=/usr/bin/setfacl -m u:photolib-ftp:r-- ftp.photowarehouse.cn.crt ftp.photowarehouse.cn.key
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=/var/lib/caddy/.local/share/caddy/certificates/acme-v02.api.letsencrypt.org-directory/ftp.photowarehouse.cn
ProtectHome=yes
PrivateTmp=yes
PrivateNetwork=yes
CapabilityBoundingSet=
```

`deploy/photolib-ftp-cert-acl.timer` 每分钟检查，覆盖续期时替换文件使旧 ACL 丢失的情况。

```ini
[Unit]
Description=Restore camera certificate read ACL after Caddy replaces its files

[Timer]
OnBootSec=15s
OnCalendar=minutely
AccuracySec=5s
Unit=photolib-ftp-cert-acl.service

[Install]
WantedBy=timers.target
```

```bash
sudo install -m 0644 deploy/photolib-ftp-cert-acl.service deploy/photolib-ftp-cert-acl.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now photolib-ftp-cert-acl.timer
sudo systemctl start photolib-ftp-cert-acl.service
sudo systemctl list-timers --all photolib-ftp-cert-acl.timer
sudo systemctl show photolib-ftp-cert-acl.service -p Result -p ExecMainStatus
sudo -u photolib-ftp test -r "$certdir/$domain.crt" && echo '证书链可读'
sudo -u photolib-ftp test -r "$certdir/$domain.key" && echo '私钥可读'
sudo -u photolib-ftp test ! -w "$certdir/$domain.key" && echo '私钥不可写'
sudo -u photolib-ftp test ! -r "$store" && echo '存储根目录不可列举'
sudo getfacl -p "$certdir/$domain.key"
```

预期四个验证提示全部出现，timer 为等待运行状态，授权单元 `Result=success`。类型为 `oneshot` 的授权服务执行完处于 `inactive (dead)` 属正常现象。核对 [ACL 实际生效权限](https://man7.org/linux/man-pages/man1/setfacl.1.html) 时看 `mask` 和 `effective`。若进程能列出存储根目录，检查已有组权限和其他授权。

Go 进程默认每分钟读一次证书。新链需通过域名、有效期、密钥配对和信任链验证，才会替换当前证书。已建立的传输继续使用原连接。续期后通常等待两个检查周期再比对，期间加载失败会保留仍有效的旧证书。若已经没有有效证书，会拒绝新 TLS 握手。管理员可在「证书状态」查看最近加载结果和 14 天内到期提示。

### 可选的手动路径

若 Caddy 使用自定义存储，可将同一证书链和私钥通过受限目录提供给 FTP。将两项同时写入第 07 节所选的 `.env`，显式路径优先。选此方案时仅授权目标文件，省略默认目录的 ACL 定时器，自行保证续期时文件同步更新。

```dotenv
FTP_TLS_CERT_FILE=/etc/photolib-camera-cert/fullchain.pem
FTP_TLS_KEY_FILE=/etc/photolib-camera-cert/privkey.pem
```

证书链顺序为域名证书、各级中间证书。两个文件均须为普通文件，不能使用符号链接。私钥只允许所有者或专用只读组/ACL 访问，例如 0600 或 0640。手工配置仍校验内嵌的 Let's Encrypt 信任根。更换配置路径要重启 FTP，仅替换文件内容时会热加载。

## 10　配置 systemd 并启动服务

`deploy/photolib-ftp.service` 的完整配置如下。systemd 为服务创建 `/var/lib/photolib-ftp`，Go 在其中创建 spool。专用用户通过 `CAP_NET_BIND_SERVICE` 绑定 21 端口。详见 [systemd.exec](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html)。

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

在包含新版 `deploy/photolib-ftp.service` 的解压目录中执行。若服务器上仍是旧包，请先更新此单元文件。已有服务切换路径时需要重启，先确认没有正在上传的相机。确认第 07 节所选的 `.env` 已就绪。若曾设置过 `EnvironmentFile=` 空值覆盖，请用 `systemctl show photolib-ftp -p DropInPaths -p EnvironmentFiles` 核对生效的路径，避免旧覆盖文件清空列表。使用第 09 步的手动证书方案时只校验第一项 unit。若把暂存目录改到 `/var/lib/photolib-ftp` 之外，还需预建目录并给该服务单独配置 `ReadWritePaths=`，保留其余文件系统保护。

```bash
sudo install -m 0644 deploy/photolib-ftp.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemd-analyze verify photolib-ftp.service photolib-ftp-cert-acl.service photolib-ftp-cert-acl.timer
sudo systemctl enable photolib-ftp
sudo systemctl restart photolib-ftp
sudo systemctl show photolib-ftp -p WorkingDirectory -p ExecStart
sudo systemctl is-enabled photolib-ftp
sudo systemctl status photolib-ftp --no-pager
sudo journalctl -u photolib-ftp -n 50 --no-pager
sudo ss -ltnp | grep -E ':(21|8093)\b'
```

**通过条件**　`enabled`、`active (running)`，监听 `0.0.0.0:21` 和 `127.0.0.1:8093`。日志应为 `TLS=required`。服务进程已运行只代表能提供管理台，证书状态还要通过下一节检查。

## 11　验收登录、证书与上传

### A. 从服务器检查网页和数据库

```bash
curl -sS -o /dev/null -w '本机首页 %{http_code}\n' http://127.0.0.1:8093/
curl -sS -o /dev/null -w 'HTTPS 首页 %{http_code}\n' https://ftp.photowarehouse.cn/
curl -sS -o /dev/null -w '未登录会话 %{http_code}\n' https://ftp.photowarehouse.cn/api/v1/me
curl -sS -o /dev/null -w '登录跳转 %{http_code}\n' https://ftp.photowarehouse.cn/auth/login
mysql -h 127.0.0.1 -u photolib_ftp -p photolib_ftp -e 'SHOW TABLES'
```

预期 HTTP 状态依次为 **200、200、401、303**。`/api/v1/me` 未登录返回 401 是预期行为。FTP 服务没有单独的 `/healthz` 路由。MySQL 应有 `ftp_account`、`ftp_upload`、`ftp_audit`。

### B. 浏览器登录并创建测试账号

1. 在手机或电脑打开 `https://ftp.photowarehouse.cn`，点击登录，确认跳转到你的 IdP，授权后能回到 FTP 管理台。
2. 使用 IdP 管理员进入「证书状态」。检查域名、签发机构、有效期、根证书名称、最近成功加载时间和警告。
3. 使用已授权的摄影师账号绑定进行中的测试选题。自定义用户名并保存创建时展示的 10 位随机密码。关闭后无法查询，重置后需更新所有相机。
4. 打开「相机连接指南」，下载根证书。下面用索尼文件名 `cacert.pem` 举例。用佳能或尼康的文件时将命令中的文件名改为 `ROOT.PEM`。

### C. 从外网核对证书

在外网的 Linux 或 WSL 测试机上，将终端切换到下载目录。用 OpenSSL 3 查看证书信息，确保只有一张自签名 CA，且 SHA-256 与管理台、[Let's Encrypt 官方根证书](https://letsencrypt.org/certificates/)一致。如果管理台显示 ISRG Root X1，其 DER 指纹去除分隔符后为 `96BCEC06264976F37460779ACF28C5A7CFE8A3C0AAE11A8FFCEE05C0BDDF08C6`。其他根请按实际名称核对。

```bash
domain=ftp.photowarehouse.cn
root=cacert.pem
grep -c '^-----BEGIN CERTIFICATE-----' "$root"
openssl x509 -in "$root" -noout -subject -issuer -fingerprint -sha256 -ext basicConstraints
openssl s_client -starttls ftp -connect "$domain:21" -servername "$domain" \
  -verify_hostname "$domain" -verify_return_error -CAfile "$root" -no-CApath -no-CAstore -brief </dev/null
```

要求输出 `Verification: OK`。接着分别查看两端实际发送的服务器证书。两条命令的 SHA-256 叶子指纹应相同，且与上面的 **根证书** 指纹不同。正常换证时两端可能短暂不一致，待 ACL 和热加载完成后复核。详见 [OpenSSL s_client](https://docs.openssl.org/3.0/man1/openssl-s_client/)。

```bash
openssl s_client -connect "$domain:443" -servername "$domain" -verify_hostname "$domain" \
  -verify_return_error </dev/null | openssl x509 -noout -dates -serial -fingerprint -sha256
openssl s_client -starttls ftp -connect "$domain:21" -servername "$domain" -verify_hostname "$domain" \
  -verify_return_error -CAfile "$root" -no-CApath -no-CAstore </dev/null | openssl x509 -noout -dates -serial -fingerprint -sha256
```

### D. 验证 EPSV、PASV 和 RAW 入库

以下两条命令会把真实文件上传到当前绑定的选题。先确认使用测试选题，准备两张有权使用且尚未入库的不同照片，替换用户名和文件名。curl 会提示输入相机密码，不要把密码拼到命令行里。

```bash
domain=ftp.photowarehouse.cn
root=cacert.pem
name=your_camera_account
curl --ssl-reqd --ftp-pasv --cacert "$root" --user "$name" \
  --connect-timeout 15 --max-time 300 -T DSC0001.JPG "ftp://$domain:21/"
curl --ssl-reqd --ftp-pasv --disable-epsv --no-ftp-skip-pasv-ip --cacert "$root" --user "$name" \
  --connect-timeout 15 --max-time 300 -T DSC0002.CR2 "ftp://$domain:21/"
```

首条优先 EPSV，第二条强制 PASV 并使用服务器通告的 IP。显式 FTPS 使用 `ftp://` 加 `--ssl-reqd`。不要使用 `-k`、隐式 FTPS 或关闭证书验证。参数参见 [curl 手册](https://curl.se/docs/manpage.html)。

1. 查看管理台「上传记录」。相机或 curl 传输完成时，照片已由 FTP 接收，仍可能在排队、转发或处理。
2. 等待两张照片均显示「已入库」，打开主站测试选题，核对摄影师、拍摄时间和缩略图，下载 RAW 对应成品，确认是 JPEG。再次传同一原件时，同一身份和选题下应复用已入库照片。
3. 在「审计日志」或数据库核对账号变化、相机登录、接收和入库结果。若想检查队列，在服务器执行下列只读查询。

```bash
mysql -h 127.0.0.1 -u photolib_ftp -p photolib_ftp
```

```sql
SELECT status, COUNT(*) AS total FROM ftp_upload GROUP BY status;
SELECT created_at, project_id, file_name, status, attempts, photo_id, message
FROM ftp_upload ORDER BY created_at DESC LIMIT 10;
SELECT created_at, action, success FROM ftp_audit ORDER BY id DESC LIMIT 12;
EXIT;
```

`QUEUED` 表示等待，`SENDING` 包括转发与主站处理，`RETRY` 表示稍后重试，`SENT` 表示已入库，`FAILED` 表示需要处理。失败的暂存原件通常在超过 24 小时后清扫，切勿依赖它保管原片。RAW 在主站使用 LibRaw 和 libjpeg-turbo 解码并按目标体积直接编码。当前单文件上限 100 MiB，超过 3200 万像素的适用 CFA 画面按半宽半高处理，实际机型和压缩模式需试传。

### 活动前检查两段队列

建议先升级主站，确认 Flyway 已执行 `V96__ftp_photo_queue.sql`，再升级 FTP 服务。两边沿用原接口和各自的数据库账号。FTP 的 `ftp_upload` 继续使用原表，主站的 `photo_ftp_queue` 只保存待领取的照片编号。主站按单实例部署，任务领取后异常中断由卡单恢复任务接手。

1. 在 FTP 库执行下方第一条查询，查看各阶段积压张数和原片体积。在主站库单独执行第二条，核对待处理数。两段队列都能看到已上传但尚未处理的同一张照片，两边的数量不能直接相加。
2. 观察 `journalctl -fu photolib-ftp` 中每分钟的接收、等待、容量拒绝和暂存用量。用 `df -h /var/lib/photolib-ftp/spool` 核对余量。高峰期间待办增加、拍摄暂停后逐步归零是预期行为。FTP 已返回 226 的照片，要等主站确认入库才会释放暂存。
3. 若 FTP 库的 `QUEUED` 增长而主站待办很少，先排查主站连通性和 OSS 出口带宽。主站待办持续增长时检查图片处理日志、CPU 和磁盘。达到约 128 张 `SENDING` 后，FTP 会暂停新增转发，继续查询已有任务。提高转发并发无法加速主站解码。接收超时、磁盘不足被拒的文件需从相机重传。配置范围和容量估算见 [活动高峰容量](README.md#活动高峰容量)。

```sql
-- FTP 服务库
SELECT status, COUNT(*) AS photos, ROUND(SUM(size)/1048576) AS source_mib, MIN(created_at) AS oldest
FROM ftp_upload WHERE status IN ('QUEUED','RETRY','SENDING') GROUP BY status;

-- PhotoLib 主站库
SELECT COUNT(*) AS waiting FROM photo_ftp_queue;
```

## 12　给摄影师的现场配置

| 相机选项 | 填写值 |
| --- | --- |
| 主机名 | `ftp.photowarehouse.cn`，不加协议、端口和路径 |
| 端口 | `21` |
| 协议 | 显式 FTPS / FTPES，安全协议开启，服务器证书验证保持开启 |
| 被动模式 | 开启 PASV |
| 登录 | 个人相机用户名、创建或重置时的 10 位密码 |
| 目标 | 主目录 `/`，通过管理台切换选题 |

将下载的文件放在存储卡根目录，核对大小写，去掉浏览器附加的 `(1)` 或 `.txt`。在相机内导入后校准日期和时间。

- [索尼 α1 II](https://helpguide.sony.net/di/ftp_2440/v1/zh-cn/contents/root_certificate.html) 使用 `cacert.pem`。插槽 1，网络选项 → 导入根证书 → FTP 功能。根证书报错时选「不连接」。
- [佳能 EOS R3](https://cam.start.canon/zh/C010/manual/html/UG-06_Network_0070.html) 使用 `ROOT.PEM`。选择播放用卡，连接选项设置 → FTP 传输设置 → 设定根证书 → 从卡加载。
- [尼康 Z5II](https://onlinemanual.nikonimglib.com/z5IIc/zh-cn-prc/nwm_connect_to_ftp_server_390.html) 使用 `ROOT.PEM`。网络 → 连接到 FTP 服务器 → 选项 → 管理根证书 → 导入。注意是否会覆盖旧根。

同一信任链正常续期后通常无需重新导入根证书。机型、固件、网络支持有差异，尤其注意[部分尼康机型的网络限制](https://onlinemanual.nikonimglib.com/z9/zh-cn-prc/ftp_servers_connecting_via_ethernet_or_wlan_guid-b94dbc91-3fd0-68a8-eedb-dc6c0d6f7736_55.html)。活动前请用现场网络测试连续传图、断网重发和切换选题。确认主站入库并另行备份原片后再清卡。

## 13　日常运维与回滚

### 常用 systemctl 命令

| 操作 | 命令 |
| --- | --- |
| 查看状态 | `sudo systemctl status photolib-ftp --no-pager` |
| 跟踪实时日志 | `sudo journalctl -u photolib-ftp -f` |
| 查看证书授权结果 | `sudo journalctl -u photolib-ftp-cert-acl.service --since '1 hour ago' --no-pager` |
| 查看授权计划 | `sudo systemctl list-timers --all photolib-ftp-cert-acl.timer` |
| 启动并设置开机启动 | `sudo systemctl enable --now photolib-ftp` |
| 临时停止 / 恢复 | `sudo systemctl stop photolib-ftp` / `sudo systemctl start photolib-ftp` |
| 修改环境文件后 | `sudo systemctl restart photolib-ftp` |
| 修改 unit 文件后 | `sudo systemctl daemon-reload && sudo systemctl restart photolib-ftp` |
| 修改 Caddyfile 后 | `sudo caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile && sudo systemctl reload caddy` |
| Caddy 例行续期后 | 无须重启。按第 11 节复核证书，检查「证书状态」 |

**程序重启会断开传输并清除网页会话**，请安排在无相机传输时。持久化的账号、审计和已入队任务保留。服务崩溃后部分任务需要等约 6 分钟租约到期。临时网络问题自动退避，最多尝试 12 次。恢复时不应手工删除 spool 或修改任务状态。

### 后续升级

先验签或按第 02 节校验新包，切换到新包解压目录。检查无在途拍摄后备份当前程序和环境。若还要迁移服务器，另做 MySQL 与暂存目录的一致备份。备份路径请记录在安全位置。

```bash
backup=$(sudo mktemp -d /var/backups/photolib-ftp.XXXXXXXX)
echo "$backup"
app=/opt/photolib-ftp-install/photolib-ftp-linux-amd64
sudo cp -p "$app/photolib-ftp" "$backup/photolib-ftp"
config=/opt/photolib-ftp-install/.env
if ! sudo test -f "$config"
then
  config=/etc/photolib-ftp/.env
fi
if ! sudo test -f "$config"
then
  config="$app/.env"
fi
sudo cp -p "$config" "$backup/.env"
sudo install -m 0755 photolib-ftp "$app/photolib-ftp.next"
sudo mv -T "$app/photolib-ftp.next" "$app/photolib-ftp"
sudo systemctl restart photolib-ftp
sudo systemctl status photolib-ftp --no-pager
```

### 退回上一版

下例用于已备份的 FTP 版本，且数据库结构与旧版本兼容。检查 `backup` 指向刚才的 FTP 备份目录。若改过环境，按需从备份恢复对应配置，注意共享令牌必须与主站保持一致。

```bash
app=/opt/photolib-ftp-install/photolib-ftp-linux-amd64
sudo test -x "$backup/photolib-ftp" &&
  sudo install -m 0755 "$backup/photolib-ftp" "$app/photolib-ftp.restore" &&
  sudo mv -T "$app/photolib-ftp.restore" "$app/photolib-ftp" &&
  sudo systemctl restart photolib-ftp
sudo journalctl -u photolib-ftp -n 40 --no-pager
```

首次上线若必须撤回，先停止 FTP 并停用定时器，再只移除本次新增的 Caddy 站点或 import，保留原有网站。已有多站点通配导入时，将 FTP 片段移到导入目录外。校验通过后再 reload。视情况撤回新增的 21 与被动端口规则、该域名 ACL 和 IdP 应用授权，不影响其他站点的 80/443。保留数据库和暂存数据，核对尚未入库的照片。主站如需回滚，使用第 05 节的独立备份并先确认数据库迁移兼容性。

## 14　故障定位

| 现象 | 优先检查 |
| --- | --- |
| 页面 502 | 先访问 `127.0.0.1:8093`，查看 FTP 服务日志、MySQL 连接和端口占用，再核对 Caddy 上游 |
| 登录后回到登录页 | IdP 应用是否允许该账号，回调是否与 `FTP_PUBLIC_URL/auth/callback` 逐字相同，实际 Client ID、密钥、域名和浏览器 Cookie 是否正确 |
| 登录成功但选题为空或提示无权 | 检查主站是否有进行中的选题、成员同步、校区和 `PROJECT_OPEN_UPLOAD`。核对主站版本和两端共享令牌 |
| 登录相机失败 | 核对显式模式和相机独立密码。确认 IdP 可达、账号启用，检查是否刚刚重置密码或多次失败触发限速 |
| 证书不可用或无根可下载 | 检查首次签发、系统时钟、域名、链完整性、权限和证书状态，重跑第 09 节的只读检查。不要关闭证书验证 |
| 443 正常，21 仍是旧证书 | 检查 timer、授权单元退出状态和手工路径是否覆盖自动发现。核对 21 和 443 是否到同一服务器 |
| 登录正常但卡在传输 | 先比较 EPSV 和 PASV 的结果。检查被动端口、公网 IPv4、NAT、FTP ALG、云安全组和两条连接的客户端 IP |
| 已接收但未入库 | 看 `ftp_upload.status` 和 `message`，检查选题是否结束、主站与签名 PUT 地址的可达性、主站日志、文件限制和磁盘余量 |
| 只在某些 RAW 上失败 | 用同一文件在主站验证，核查机型压缩模式、文件大小与原生组件。无法解码时请保留原件，另传机内 JPEG |
| 服务启动报权限错误 | 查 `journalctl`。21 需要低端口能力，spool 需要写权限。`203/EXEC` 检查二进制路径、架构和可执行位 |

**上线完成的判断**　网页登录成功、正确选题可选、证书验证通过、PASV 和 EPSV 可上传、主站图库可见 JPEG 及缩略图、两边审计可追溯。协议客户端测试与真机兼容性验收分开记录。本文提供的是部署与验收步骤，现场证书、云防火墙、OSS 和相机仍需在实际环境逐项确认。
