// Command networkguard owns only the medai17 inet and bridge tables.
// Use systemd socket activation so the API never needs CAP_NET_ADMIN.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/service/networkpolicy"
)

const usage = `networkguard -dns IPv4 -mirror IPv4 [-public-web]
适用范围：单机 Docker，新建专用 medai-isolated 网桥，禁止复用训练网桥。
上线前确认 br-medai17、172.30.17.0/24 和 inet/bridge medai17 表未占用，
内核支持 nft bridge 和 inet，宿主机管理口和依赖源不共用地址与端口。
预建 bridge 网络并指定上述子网、com.docker.network.bridge.name=br-medai17、
com.docker.network.bridge.enable_icc=false，禁 IPv6，禁止其他容器加入。
默认只使用受控 DNS 和 HTTPS 依赖镜像。-public-web 仅适用于配套的
medai-web-egress 服务和独立引擎网络命名空间。部署前先在专用测试机
核验双实例隔离、受控服务可用性、撤回和重启。不得中断现有训练。
为独立服务配置 StateDirectory=medai-network (0700)、CAP_NET_ADMIN 和
systemd ListenStream=/run/medai-network.sock (0660，仅 API 服务组可连接)。
使隔离服务先于 API 启动，并给 API 设置 MEDAI_NETWORK_SOCKET 为此路径。
管理员通过 /hostSystem/networkPolicy 查看规则和审计，POST/DELETE 使用
{"ip":"192.0.2.10","port":8443} 添加/撤销单一 TCP 服务。ready 仅代表规则，
实例准入还要检查 Docker。存量实例待训练结束后迁移，禁止原地接入。
回退前关闭自助入口，排空隔离实例，保留策略和审计备份，再停用服务和套接字，
仅清理专用网桥及两张 medai17 表。恢复旧版管理员配置，禁止清空全机规则。
`

func main() {
	dns := flag.String("dns", "", "approved resolver IPv4")
	mirror := flag.String("mirror", "", "approved HTTPS dependency mirror IPv4")
	publicWeb := flag.Bool("public-web", false, "allow HTTP and HTTPS through the filtered m17-out link")
	flag.Usage = func() { flag.CommandLine.Output().Write([]byte(usage)) }
	flag.Parse()
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		log.Fatal("expected one systemd Unix listener")
	}
	file := os.NewFile(3, "networkguard")
	listener, err := net.FileListener(file)
	file.Close()
	if err != nil {
		log.Fatal(err)
	}
	if listener.Addr().Network() != "unix" {
		log.Fatal("expected Unix socket")
	}
	guard, err := networkpolicy.OpenWithWeb("/var/lib/medai-network", "/usr/sbin/nft", *dns, *mirror, *publicWeb)
	if err != nil {
		log.Fatal(err)
	}
	server := http.Server{Handler: guard, ReadTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 10 * time.Second}
	log.Fatal(server.Serve(listener))
}
