package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"time"

	"yunway/gate/internal/proxy"
)

// cmdSniff 是 M0 的验证工具：临时监听一个端口，打印 RDP 客户端发来的第一个包，
// 用来确认 mstsc / 远程桌面控件发送 loadbalanceinfo 的确切格式。不需要配置文件。
func cmdSniff(args []string) error {
	fs := flag.NewFlagSet("sniff", flag.ExitOnError)
	listen := fs.String("listen", ":13389", "监听地址")
	count := fs.Int("count", 1, "收到几个连接后退出（0 表示一直运行）")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "用法: yunway-gate sniff [-listen :13389] [-count 1]")
		fmt.Fprintln(os.Stderr, "")
		fmt.Fprintln(os.Stderr, "在 Gate 上运行后，用 mstsc 打开一个 full address 指向这里、带 loadbalanceinfo 的 .rdp 文件，")
		fmt.Fprintln(os.Stderr, "这里会打印出第一个包的内容。mstsc 随后会报连接失败，这是正常的。")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	fmt.Printf("正在监听 %s，等待 RDP 客户端连接...\n", ln.Addr())

	for n := 0; *count == 0 || n < *count; n++ {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		fmt.Printf("\n=== %s 来自 %s ===\n", time.Now().Format("15:04:05"), c.RemoteAddr())
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		pkt, err := proxy.ReadFirstPacket(c)
		c.Close()
		if err != nil {
			fmt.Printf("读取第一个包失败: %v\n", err)
			continue
		}
		fmt.Printf("原始字节:\n% x\n", pkt)
		fmt.Print(proxy.Describe(pkt))
	}
	return nil
}
