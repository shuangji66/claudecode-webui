// Package debindex 读 Debian 镜像的 Packages.gz 索引，回答「某个包现在最新是哪一版、
// 文件名与 SHA-256 是什么」，并提供 dpkg 的版本比较规则。
//
// 为什么需要它：bubblewrap（命令沙箱依赖）与 fonts-noto-cjk（中文字体）都是 Debian 包，
// 以前把版本号与 SHA-256 写死在代码里，升级只能跟着 ccweb 发版。索引里本来就带
// Version / Filename / SHA256，解绑后安装与更新都能按线上最新版走，且仍有摘要校验。
package debindex

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Package 是 Packages 索引里一条记录中我们关心的字段。
type Package struct {
	Name     string
	Version  string
	Filename string
	SHA256   string
	Size     int64
}

// Fetch 从 Packages.gz 地址里取指定包名的第一条（每个源里同名包只有一条最新记录）。
func Fetch(ctx context.Context, client *http.Client, url, userAgent, pkg string) (Package, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Package{}, fmt.Errorf("debindex: 构造索引请求: %w", err)
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return Package{}, fmt.Errorf("debindex: 读取索引: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Package{}, fmt.Errorf("debindex: 索引 %s 返回 HTTP %d", url, resp.StatusCode)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		return Package{}, fmt.Errorf("debindex: 解压索引: %w", err)
	}
	defer zr.Close()

	br := bufio.NewReaderSize(zr, 64<<10)
	var cur Package
	inStanza := false
	for {
		line, rerr := br.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if inStanza && cur.Name == pkg {
				return cur, nil
			}
			cur = Package{}
			inStanza = false
			if rerr != nil {
				break
			}
			continue
		}
		inStanza = true
		if strings.HasPrefix(line, "Package: ") {
			cur.Name = strings.TrimSpace(strings.TrimPrefix(line, "Package: "))
		} else if strings.HasPrefix(line, "Version: ") {
			cur.Version = strings.TrimSpace(strings.TrimPrefix(line, "Version: "))
		} else if strings.HasPrefix(line, "Filename: ") {
			cur.Filename = strings.TrimSpace(strings.TrimPrefix(line, "Filename: "))
		} else if strings.HasPrefix(line, "SHA256: ") {
			cur.SHA256 = strings.TrimSpace(strings.TrimPrefix(line, "SHA256: "))
		} else if strings.HasPrefix(line, "Size: ") {
			if n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "Size: ")), 10, 64); err == nil {
				cur.Size = n
			}
		}
		if rerr != nil {
			if inStanza && cur.Name == pkg {
				return cur, nil
			}
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return Package{}, err
	}
	return Package{}, fmt.Errorf("debindex: 索引 %s 里没有包 %s", url, pkg)
}

// CompareVersions 按 Debian 版本号规则比较 a 与 b（a 新返回 1，相同 0，a 旧 -1）。
// 规则与 dpkg 的 verrevcmp 一致：epoch 数值优先，其后 upstream 与 revision 逐段比较；
// `~` 排在一切之前，数字段按数值比较，字母排在非字母前。
func CompareVersions(a, b string) int {
	ae, au, ar := splitDebVersion(a)
	be, bu, br := splitDebVersion(b)
	if ae != be {
		if ae > be {
			return 1
		}
		return -1
	}
	if c := comparePart(au, bu); c != 0 {
		return c
	}
	return comparePart(ar, br)
}

func splitDebVersion(v string) (epoch int, upstream, revision string) {
	if i := strings.IndexByte(v, ':'); i >= 0 {
		if n, err := strconv.Atoi(v[:i]); err == nil {
			epoch = n
			v = v[i+1:]
		}
	}
	if i := strings.LastIndexByte(v, '-'); i >= 0 {
		revision = v[i+1:]
		v = v[:i]
	}
	return epoch, v, revision
}

func debOrder(c byte) int {
	switch {
	case c == '~':
		return -1
	case c == 0:
		return 0
	case c >= '0' && c <= '9':
		return 0 // 数字段走单独的数值比较
	case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
		return int(c)
	default:
		return int(c) + 256
	}
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func comparePart(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) || ib < len(b) {
		// 非数字段逐字符比较（含 ~ 与终止符）。
		for (ia < len(a) && !isDigit(a[ia])) || (ib < len(b) && !isDigit(b[ib])) {
			var ca, cb byte
			if ia < len(a) && !isDigit(a[ia]) {
				ca = a[ia]
				ia++
			}
			if ib < len(b) && !isDigit(b[ib]) {
				cb = b[ib]
				ib++
			}
			oa, ob := debOrder(ca), debOrder(cb)
			if oa != ob {
				if oa > ob {
					return 1
				}
				return -1
			}
		}
		// 数字段按数值比较：跳过前导 0，位数多者更大。
		sa := ia
		for ia < len(a) && isDigit(a[ia]) {
			ia++
		}
		sb := ib
		for ib < len(b) && isDigit(b[ib]) {
			ib++
		}
		na := strings.TrimLeft(a[sa:ia], "0")
		nb := strings.TrimLeft(b[sb:ib], "0")
		if len(na) != len(nb) {
			if len(na) > len(nb) {
				return 1
			}
			return -1
		}
		if na != nb {
			if na > nb {
				return 1
			}
			return -1
		}
	}
	return 0
}

// ErrNotInstalled 只是给调用方一个显式的空值错误（目前未使用，保留给未来索引缺失）。
var ErrNotInstalled = errors.New("debindex: 未安装")
