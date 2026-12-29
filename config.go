package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"
)

var extensions = strings.Fields("jpg jpeg png gif arw sr2 srf cr2 cr3 crw nef nrw dng raf orf rw2 pef raw rwl srw 3fr fff iiq mos mef dcr kdc erf mrw x3f")

type serverInfo struct {
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	TLS        string   `json:"tls"`
	MaxBytes   int64    `json:"maxBytes"`
	Extensions []string `json:"extensions"`
}

type config struct {
	webAddr, ftpAddr, publicURL, idpURL, clientID, clientSecret string
	baseURL, siteURL, token, dsn, spool, passiveIP              string
	maxSpool                                                    int64
	minFree                                                     int64
	maxClients, maxUploads, forwardWorkers                      int
	uploadWait                                                  time.Duration
	firstPort, lastPort                                         int
	certs                                                       *CertManager
	info                                                        serverInfo
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func (c *config) loadCapacity() error {
	var minFreeMB int
	for _, setting := range []struct {
		key                 string
		dest                *int
		fallback, low, high int
	}{
		{"FTP_MAX_CLIENTS", &c.maxClients, 128, 1, 512},
		{"FTP_MAX_UPLOADS", &c.maxUploads, 16, 1, 128},
		{"FTP_FORWARD_WORKERS", &c.forwardWorkers, 2, 1, 8},
		{"FTP_MIN_FREE_MB", &minFreeMB, 1024, 0, 1 << 30},
	} {
		n, err := strconv.Atoi(env(setting.key, strconv.Itoa(setting.fallback)))
		if err != nil || n < setting.low || n > setting.high {
			return fmt.Errorf("%s 应为 %d 到 %d 之间的整数", setting.key, setting.low, setting.high)
		}
		*setting.dest = n
	}
	c.minFree = int64(minFreeMB) << 20
	wait, err := time.ParseDuration(env("FTP_UPLOAD_WAIT", "15s"))
	if err != nil || wait < time.Second || wait > 30*time.Second {
		return errors.New("FTP_UPLOAD_WAIT 应在 1s 到 30s 之间")
	}
	c.uploadWait = wait
	return nil
}

func origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return "", errors.New("请使用 HTTPS 源地址（本机可使用 HTTP），不包含路径")
	}
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	} else {
		host = strings.TrimSuffix(host, ":80")
	}
	return u.Scheme + "://" + host, nil
}

func loadConfig() (config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return config{}, errors.New(".env 读取失败")
	}
	c := config{
		webAddr:  env("FTP_HTTP_ADDR", "127.0.0.1:8093"),
		ftpAddr:  env("FTP_LISTEN_ADDR", "0.0.0.0:21"),
		clientID: env("IDP_CLIENT_ID", "photolib-ftp"), clientSecret: env("IDP_CLIENT_SECRET", ""),
		token: env("PHOTOLIB_FTP_TOKEN", ""), spool: env("FTP_SPOOL_DIR", "spool"),
		passiveIP: env("FTP_PASSIVE_IP", ""),
	}
	for key, dest := range map[string]*string{"FTP_PUBLIC_URL": &c.publicURL, "IDP_PUBLIC_URL": &c.idpURL, "PHOTOLIB_BASE_URL": &c.baseURL} {
		val, err := origin(env(key, ""))
		if err != nil {
			return c, fmt.Errorf("%s: %w", key, err)
		}
		*dest = val
	}
	var err error
	c.siteURL, err = origin(env("PHOTOLIB_PUBLIC_URL", c.baseURL))
	if err != nil {
		return c, fmt.Errorf("PHOTOLIB_PUBLIC_URL: %w", err)
	}
	if len(c.clientSecret) < 16 || len(c.token) < 32 || strings.ContainsAny(c.clientSecret+c.token, " \t\r\n") || c.token == c.clientSecret {
		return c, errors.New("请分别配置 IDP_CLIENT_SECRET（至少 16 位）和 PHOTOLIB_FTP_TOKEN（至少 32 位）")
	}
	dsn, err := mysql.ParseDSN(env("FTP_DB_DSN", ""))
	if err != nil || dsn.DBName == "" || dsn.User == "" {
		return c, errors.New("FTP_DB_DSN 缺失或无效")
	}
	dsn.ParseTime = true
	dsn.Loc = time.UTC
	if dsn.Params == nil {
		dsn.Params = map[string]string{}
	}
	dsn.Params["time_zone"] = "'+00:00'"
	dsn.Params["charset"] = "utf8mb4"
	dsn.Timeout, dsn.ReadTimeout, dsn.WriteTimeout = 5*time.Second, 15*time.Second, 15*time.Second
	c.dsn = dsn.FormatDSN()

	site, _ := url.Parse(c.publicURL)
	_, port, err := net.SplitHostPort(c.ftpAddr)
	if err != nil {
		return c, errors.New("FTP_LISTEN_ADDR 无效")
	}
	c.info = serverInfo{Host: env("FTP_PUBLIC_HOST", env("FTP_TLS_DOMAIN", site.Hostname())), TLS: "required", Extensions: extensions}
	if strings.ContainsAny(c.info.Host, " /\\?#") {
		return c, errors.New("FTP_PUBLIC_HOST 应是主机名")
	}
	c.info.Port, _ = strconv.Atoi(env("FTP_PUBLIC_PORT", port))
	c.firstPort, _ = strconv.Atoi(env("FTP_PASSIVE_MIN", "50000"))
	c.lastPort, _ = strconv.Atoi(env("FTP_PASSIVE_MAX", "50049"))
	if c.info.Port < 1 || c.info.Port > 65535 || c.firstPort < 1024 || c.lastPort > 65535 || c.firstPort > c.lastPort || (c.passiveIP != "" && net.ParseIP(c.passiveIP).To4() == nil) {
		return c, errors.New("FTP 端口范围或被动模式 IPv4 地址无效")
	}
	maxMB, _ := strconv.Atoi(env("FTP_MAX_FILE_MB", "100"))
	spoolMB, _ := strconv.Atoi(env("FTP_MAX_SPOOL_MB", "10240"))
	if maxMB < 1 || maxMB > 100 || spoolMB < maxMB || spoolMB > 1<<30 {
		return c, errors.New("单张限额应为 1~100 MiB，且不超过本地队列总限额")
	}
	c.info.MaxBytes, c.maxSpool = int64(maxMB)<<20, int64(spoolMB)<<20
	if err := c.loadCapacity(); err != nil {
		return c, err
	}
	switch strings.ToLower(env("FTP_TLS_REQUIRED", "true")) {
	case "true":
	case "false":
		c.info.TLS = "optional"
		if env("FTP_TLS_DOMAIN", "") == "" && env("FTP_TLS_CADDY_STORAGE", "") == "" && env("FTP_TLS_CERT_FILE", "") == "" && env("FTP_TLS_KEY_FILE", "") == "" {
			c.info.TLS = "off"
			return c, nil
		}
	default:
		return c, errors.New("FTP_TLS_REQUIRED 必须为 true 或 false")
	}
	c.certs, err = NewCertManager(env("FTP_TLS_DOMAIN", c.info.Host))
	if err != nil {
		return c, err
	}
	return c, nil
}
