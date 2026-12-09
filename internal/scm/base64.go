package scm

import (
	"encoding/base64"
	"encoding/json"
	"errors"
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

func isNotFound(err error) bool {
	return hasHTTPStatus(err, 404)
}

func hasHTTPStatus(err error, status int) bool {
	var response *httpStatusError
	return errors.As(err, &response) && response.status == status
}
