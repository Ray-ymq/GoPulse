package follow

import (
	"errors"
	"fmt"
	"strconv"
)

// errNotPositive 表示不是不带符号与前导零的正十进制整数。
var errNotPositive = errors.New("不是正整数")

// parsePathID 解析路径中的目标用户 ID：只接受正十进制整数，
// 不接受符号、空白与前导零，避免把无效 ID 当成合法用户。
func parsePathID(raw string) (int64, error) {
	id, err := parsePositiveDecimal(raw)
	if err != nil {
		return 0, invalid("userId 必须是正整数")
	}
	return id, nil
}

// parsePositiveDecimal 只接受正十进制整数，超出 int64 范围同样报错。
func parsePositiveDecimal(s string) (int64, error) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, errNotPositive
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errNotPositive
		}
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errNotPositive, err)
	}
	return id, nil
}
