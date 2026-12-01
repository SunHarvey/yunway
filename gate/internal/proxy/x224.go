package proxy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// RDP 连接的第一个包是 TPKT 封装的 X.224 连接请求（Connection Request）：
//
//	TPKT 头（4 字节）：版本 0x03、保留 0x00、总长度（2 字节，大端，含 TPKT 头）
//	X.224 CR（7 字节）：长度指示 LI、CR 代码 0xE0、目标引用(2)、源引用(2)、类别选项(1)
//	可变部分：路由令牌 routingToken 或 cookie，以 "\r\n" 结尾（可选）
//	RDP_NEG_REQ（8 字节，可选）
//
// mstsc 会把 .rdp 文件里的 loadbalanceinfo（或控件的 LoadBalanceInfo 属性）放进 routingToken。
// Windows 服务器会忽略这个字段，所以代理读出令牌后，可以把整个包原样转发给 Windows。

const (
	tpktHeaderLen   = 4
	x224FixedLen    = 7
	minFirstPacket  = tpktHeaderLen + x224FixedLen
	maxFirstPacket  = 512
	tokenPrefix     = "yw1."
	cookiePrefix    = "Cookie:"
	x224CRCodeMask  = 0xF0
	x224CRCode      = 0xE0
	tpktVersion     = 0x03
	variablePartOff = tpktHeaderLen + x224FixedLen
)

var (
	// ErrBadPacket 表示第一个包不是合法的 RDP 连接请求（比如端口扫描、HTTP 请求）。
	ErrBadPacket = errors.New("不是合法的 RDP 连接请求")
	// ErrNoToken 表示连接请求里没有云栈令牌（比如直接用 mstsc 连代理而没有带 loadbalanceinfo）。
	ErrNoToken = errors.New("连接请求中没有云栈令牌")
)

// ReadFirstPacket 读取一个完整的 TPKT 包，并校验它是 X.224 连接请求。
func ReadFirstPacket(r io.Reader) ([]byte, error) {
	hdr := make([]byte, tpktHeaderLen)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, err
	}
	if hdr[0] != tpktVersion {
		return nil, ErrBadPacket
	}
	n := int(binary.BigEndian.Uint16(hdr[2:4]))
	if n < minFirstPacket || n > maxFirstPacket {
		return nil, ErrBadPacket
	}
	pkt := make([]byte, n)
	copy(pkt, hdr)
	if _, err := io.ReadFull(r, pkt[tpktHeaderLen:]); err != nil {
		return nil, err
	}
	if pkt[5]&x224CRCodeMask != x224CRCode {
		return nil, ErrBadPacket
	}
	// LI 是 X.224 部分除自身以外的长度，正常等于包长 - TPKT 头 - 1，不能超出包的范围。
	if int(pkt[4]) > n-tpktHeaderLen-1 || int(pkt[4]) < x224FixedLen-1 {
		return nil, ErrBadPacket
	}
	return pkt, nil
}

// VariablePart 返回 X.224 连接请求中 routingToken/cookie 所在的那一行（不含结尾的 \r\n）。
// 第二个返回值表示是否找到了 \r\n 结尾。
func VariablePart(pkt []byte) ([]byte, bool) {
	if len(pkt) <= variablePartOff {
		return nil, false
	}
	body := pkt[variablePartOff:]
	i := bytes.Index(body, []byte("\r\n"))
	if i < 0 {
		return nil, false
	}
	return body[:i], true
}

// ExtractToken 从连接请求中取出云栈令牌。
//
// 为了兼容不同客户端的编码差异，这里在路由行里查找 "yw1." 开头的片段，
// 一直取到空白或行尾，而不要求整行恰好等于令牌。
func ExtractToken(pkt []byte) (string, error) {
	line, ok := VariablePart(pkt)
	if !ok {
		return "", ErrNoToken
	}
	s := string(line)
	if strings.HasPrefix(s, cookiePrefix) && !strings.Contains(s, tokenPrefix) {
		return "", ErrNoToken
	}
	i := strings.Index(s, tokenPrefix)
	if i < 0 {
		return "", ErrNoToken
	}
	tok := s[i:]
	if j := strings.IndexFunc(tok, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == 0
	}); j >= 0 {
		tok = tok[:j]
	}
	return tok, nil
}

// BuildConnectionRequest 构造一个 X.224 连接请求（测试和自检工具使用）。
// routing 为空时不带可变部分；withNeg 为 true 时附带 RDP_NEG_REQ（请求 TLS + CredSSP）。
func BuildConnectionRequest(routing string, withNeg bool) []byte {
	var body bytes.Buffer
	// X.224 CR 固定部分（LI 稍后填）
	body.Write([]byte{0, x224CRCode, 0, 0, 0, 0, 0})
	if routing != "" {
		body.WriteString(routing)
		body.WriteString("\r\n")
	}
	if withNeg {
		// type=0x01, flags=0, length=8, requestedProtocols=PROTOCOL_SSL|PROTOCOL_HYBRID (0x3)
		body.Write([]byte{0x01, 0x00, 0x08, 0x00, 0x03, 0x00, 0x00, 0x00})
	}
	b := body.Bytes()
	b[0] = byte(len(b) - 1)
	pkt := make([]byte, tpktHeaderLen+len(b))
	pkt[0] = tpktVersion
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	copy(pkt[tpktHeaderLen:], b)
	return pkt
}

// Describe 把连接请求解析成便于人看的文字（sniff 子命令使用）。
func Describe(pkt []byte) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "包长度: %d 字节\n", len(pkt))
	if len(pkt) >= minFirstPacket {
		fmt.Fprintf(&sb, "X.224 LI=%d, CR 代码=0x%02X\n", pkt[4], pkt[5])
	}
	line, ok := VariablePart(pkt)
	if ok {
		fmt.Fprintf(&sb, "路由行（到 \\r\\n 为止）: %q\n", string(line))
		fmt.Fprintf(&sb, "路由行十六进制: % x\n", line)
	} else {
		sb.WriteString("路由行: 未找到 \\r\\n（客户端没有发送 loadbalanceinfo/cookie）\n")
	}
	if tok, err := ExtractToken(pkt); err == nil {
		fmt.Fprintf(&sb, "识别到云栈令牌: %s\n", tok)
	} else {
		fmt.Fprintf(&sb, "云栈令牌: %v\n", err)
	}
	// 查找 RDP_NEG_REQ：位于末尾 8 字节，type=0x01
	if len(pkt) >= minFirstPacket+8 {
		neg := pkt[len(pkt)-8:]
		if neg[0] == 0x01 && neg[2] == 0x08 {
			proto := binary.LittleEndian.Uint32(neg[4:8])
			fmt.Fprintf(&sb, "RDP_NEG_REQ: requestedProtocols=0x%X（1=TLS, 2=CredSSP/NLA, 8=RDSTLS）\n", proto)
		}
	}
	return sb.String()
}
