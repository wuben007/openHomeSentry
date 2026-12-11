package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// RestoreScan 扫描联通云盘历史目录并重建本地索引
// 参数：stream_id 可选，仅恢复指定流；preview=true 只统计不写库
func (h *Handler) RestoreScan(c *gin.Context) {
	streamID := c.Query("stream_id")
	preview := c.Query("preview") == "true"

	if preview {
		result, err := h.restore.Preview(c.Request.Context())
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
		return
	}

	var (
		record interface{}
		err    error
	)
	if streamID != "" {
		record, err = h.restore.ScanStream(c.Request.Context(), streamID)
	} else {
		record, err = h.restore.ScanAll(c.Request.Context())
	}
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, record)
}

// RestoreRecords 返回历史恢复记录
func (h *Handler) RestoreRecords(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	records, err := h.restore.ListRecords(limit)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, records)
}
