// Package snowflake 封装雪花 ID 生成器，保证节点号合法。
package snowflake

import (
	"fmt"

	lib "github.com/bwmarrin/snowflake"
)

// MaxNodeID 是雪花算法支持的节点号上限。
const MaxNodeID = 1023

// New 创建雪花 ID 生成器。
func New(nodeID int64) (*lib.Node, error) {
	if nodeID < 0 || nodeID > MaxNodeID {
		return nil, fmt.Errorf("雪花节点号必须在 0-%d 之间，当前为 %d", MaxNodeID, nodeID)
	}
	node, err := lib.NewNode(nodeID)
	if err != nil {
		return nil, fmt.Errorf("初始化雪花 ID 生成器: %w", err)
	}
	return node, nil
}
