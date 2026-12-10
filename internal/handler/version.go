package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Furry-Drama-Tracker/backend/internal/buildinfo"
)

// Version 处理器：GET /api/version。返回后端构建期的提交号等信息，
// 供前端右下角展示双仓标签（f:<前端前 8 位> b:<后端前 8 位>）。
//
// 公开只读端点，无认证、无数据库访问：进程生命周期内结果恒定，允许短缓存。
// 探测失败时 commit 为 "unknown"（前端据此显示 b:unknown），不返回 5xx，
// 否则版本号展示会因一次探测失败而整体消失。
// @Summary 后端提交号
// @Description 返回后端二进制的短提交号（前 8 位）、来源与构建信息，供前端展示双仓版本标签。
// @Tags 系统
// @Produce json
// @Success 200 {object} buildinfo.Info
// @Router /version [get]
func Version() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=60")
		c.JSON(http.StatusOK, buildinfo.Get())
	}
}
