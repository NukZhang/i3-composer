package scm

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// 两个小工具：平台上常见「带换行的 base64」与「同一段 JSON 解析」。
//
// 为什么单独成文件：树、文件、issue 三处都要做这两件事，散在各处的写法迟早会漂移
// （比如某处忘了去掉 base64 里的换行，只有大文件才复现）。

func jsonUnmarshal(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}

func base64Decode(s string) ([]byte, error) {
	// GitHub 的 contents 接口把 base64 按 60 字符折行；不去掉换行会解码失败。
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	return base64.StdEncoding.DecodeString(s)
}

// isNotFound 判断错误文本里是否带 404。
//
// doRaw 把非 2xx 包成「METHOD URL：HTTP 404 原文」，没有专门的错误类型；
// 在这里按文本判是务实做法——但只在「读分支提交」这种明确可能是空仓库的路径上用，
// 别的 404 仍然当错误。
func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "HTTP 404")
}
