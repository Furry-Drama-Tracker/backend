package model

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// Episode 剧集文档（episodes 集合）。字段形态与既有集合数据一致（勿改 bson 标签）；
// 内容域各路由共用本模型。
type Episode struct {
	ExtraVideos          []ExtraVideo         `bson:"extraVideos,omitempty" json:"extraVideos,omitempty"`
	ID                   primitive.ObjectID   `bson:"_id,omitempty" json:"_id"`
	Title                string               `bson:"title" json:"title"`
	TitleEn              string               `bson:"titleEn" json:"titleEn"`
	TitleJa              string               `bson:"titleJa" json:"titleJa"`
	Description          string               `bson:"description" json:"description"`
	DescriptionEn        string               `bson:"descriptionEn" json:"descriptionEn"`
	DescriptionJa        string               `bson:"descriptionJa" json:"descriptionJa"`
	CoverImage           string               `bson:"coverImage" json:"coverImage"`
	TotalEpisodes        *int                 `bson:"totalEpisodes" json:"totalEpisodes"`
	CurrentEpisodes      int                  `bson:"currentEpisodes" json:"currentEpisodes"`
	Status               string               `bson:"status" json:"status"`
	Category             []string             `bson:"category" json:"category"`
	Tags                 []string             `bson:"tags" json:"tags"`
	PlatformLinks        primitive.M          `bson:"platformLinks" json:"platformLinks"`
	Views                int64                `bson:"views" json:"views"`
	AverageRating        float64              `bson:"averageRating" json:"averageRating"`
	RatingCount          int                  `bson:"ratingCount" json:"ratingCount"`
	UpdateDay            string               `bson:"updateDay" json:"updateDay"`
	PremiereDate         *time.Time           `bson:"premiereDate" json:"premiereDate"`
	CreatedBy            *primitive.ObjectID  `bson:"createdBy" json:"createdBy"`
	HideCreator          bool                 `bson:"hideCreator" json:"hideCreator"`
	AllowedEditors       []primitive.ObjectID `bson:"allowedEditors" json:"allowedEditors"`
	CustomAuthors        []primitive.ObjectID `bson:"customAuthors" json:"customAuthors"`
	QQGroupLink          string               `bson:"qqGroupLink" json:"qqGroupLink"`
	QQGroupNumber        string               `bson:"qqGroupNumber" json:"qqGroupNumber"`
	ReviewStatus         string               `bson:"reviewStatus" json:"reviewStatus"`
	ReviewNote           string               `bson:"reviewNote" json:"reviewNote"`
	PendingChanges       primitive.M          `bson:"pendingChanges" json:"pendingChanges"`
	HasPendingChanges    bool                 `bson:"hasPendingChanges" json:"hasPendingChanges"`
	PendingChangeSummary string               `bson:"pendingChangeSummary" json:"pendingChangeSummary"`
	ReviewedBy           *primitive.ObjectID  `bson:"reviewedBy" json:"reviewedBy"`
	ReviewedAt           *time.Time           `bson:"reviewedAt" json:"reviewedAt"`
	CreatedAt            time.Time            `bson:"createdAt" json:"createdAt"`
	UpdatedAt            time.Time            `bson:"updatedAt" json:"updatedAt"`
	// VersionKey 是文档版本键 __v（整文档覆盖保存时自增；定点更新不变）。
	VersionKey int `bson:"__v,omitempty" json:"__v"`
}

// ToVersionData 生成 EpisodeVersion.data 快照（把文档展开为原生 BSON 类型存入 Mixed）。
// 值为原生 BSON 类型（ObjectID/Date/数组/map），供审核域读取与应用。
func (e *Episode) ToVersionData() primitive.M {
	data := primitive.M{
		"_id":                  e.ID,
		"title":                e.Title,
		"titleEn":              e.TitleEn,
		"titleJa":              e.TitleJa,
		"description":          e.Description,
		"descriptionEn":        e.DescriptionEn,
		"descriptionJa":        e.DescriptionJa,
		"coverImage":           e.CoverImage,
		"extraVideos":          e.ExtraVideos,
		"currentEpisodes":      e.CurrentEpisodes,
		"status":               e.Status,
		"category":             e.Category,
		"tags":                 e.Tags,
		"views":                e.Views,
		"averageRating":        e.AverageRating,
		"ratingCount":          e.RatingCount,
		"updateDay":            e.UpdateDay,
		"hideCreator":          e.HideCreator,
		"qqGroupLink":          e.QQGroupLink,
		"qqGroupNumber":        e.QQGroupNumber,
		"reviewStatus":         e.ReviewStatus,
		"reviewNote":           e.ReviewNote,
		"hasPendingChanges":    e.HasPendingChanges,
		"pendingChangeSummary": e.PendingChangeSummary,
		"createdAt":            e.CreatedAt,
		"updatedAt":            e.UpdatedAt,
		"__v":                  e.VersionKey,
	}
	data["totalEpisodes"] = nil
	if e.TotalEpisodes != nil {
		data["totalEpisodes"] = *e.TotalEpisodes
	}
	data["premiereDate"] = nil
	if e.PremiereDate != nil {
		data["premiereDate"] = *e.PremiereDate
	}
	data["createdBy"] = nil
	if e.CreatedBy != nil {
		data["createdBy"] = *e.CreatedBy
	}
	data["allowedEditors"] = e.AllowedEditors
	if e.AllowedEditors == nil {
		data["allowedEditors"] = []primitive.ObjectID{}
	}
	data["customAuthors"] = e.CustomAuthors
	if e.CustomAuthors == nil {
		data["customAuthors"] = []primitive.ObjectID{}
	}
	data["platformLinks"] = e.PlatformLinks
	if e.PlatformLinks == nil {
		data["platformLinks"] = primitive.M{}
	}
	data["pendingChanges"] = nil
	if e.PendingChanges != nil {
		data["pendingChanges"] = e.PendingChanges
	}
	data["reviewedBy"] = nil
	if e.ReviewedBy != nil {
		data["reviewedBy"] = *e.ReviewedBy
	}
	data["reviewedAt"] = nil
	if e.ReviewedAt != nil {
		data["reviewedAt"] = *e.ReviewedAt
	}
	return data
}

// ExtraVideo 是独立于正片编号和进度的附加视频。
type ExtraVideo struct {
	Kind       string `bson:"kind" json:"kind"`
	Title      string `bson:"title" json:"title"`
	URL        string `bson:"url" json:"url"`
	CoverImage string `bson:"coverImage" json:"coverImage"`
}

// SingleLinkReview 不参与公开单集序列化。每次送审生成新的版本号。
type SingleLinkReview struct {
	// nil 表示不修改封面（兼容旧链接申请），空字符串表示移除封面。
	CoverImage  *string            `bson:"coverImage,omitempty" json:"coverImage,omitempty"`
	Revision    primitive.ObjectID `bson:"revision" json:"revision"`
	SubmittedBy primitive.ObjectID `bson:"submittedBy" json:"submittedBy"`
	Links       primitive.M        `bson:"links" json:"links"`
	Status      string             `bson:"status" json:"status"`
	Note        string             `bson:"note,omitempty" json:"note,omitempty"`
}

// SingleEpisode 单集文档（singleepisodes 集合）。
type SingleEpisode struct {
	CoverImage    string             `bson:"coverImage,omitempty" json:"coverImage,omitempty"`
	LinkReview    *SingleLinkReview  `bson:"linkReview,omitempty" json:"-"`
	ID            primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	EpisodeID     primitive.ObjectID `bson:"episodeId" json:"episodeId"`
	EpisodeNumber int                `bson:"episodeNumber" json:"episodeNumber"`
	// EpisodeLabel 是显示用集数序号（自由字符串，如“1（上）”“1（番外）”）。
	// 为空时前端/文案回退到 episodeNumber；episodeNumber 仍是排序与计数依据。
	EpisodeLabel  string      `bson:"episodeLabel" json:"episodeLabel"`
	Title         string      `bson:"title" json:"title"`
	TitleEn       string      `bson:"titleEn" json:"titleEn"`
	TitleJa       string      `bson:"titleJa" json:"titleJa"`
	Duration      string      `bson:"duration" json:"duration"`
	PlatformLinks primitive.M `bson:"platformLinks" json:"platformLinks"`
	Views         int64       `bson:"views" json:"views"`
	ReleaseDate   *time.Time  `bson:"releaseDate" json:"releaseDate"`
	ScheduledDate *time.Time  `bson:"scheduledDate" json:"scheduledDate"`
	IsScheduled   bool        `bson:"isScheduled" json:"isScheduled"`
	PremiereDate  *time.Time  `bson:"premiereDate" json:"premiereDate"`
	IsUpcoming    bool        `bson:"isUpcoming" json:"isUpcoming"`
	// VersionKey 是文档版本键 __v。
	VersionKey int `bson:"__v,omitempty" json:"__v"`
}

// EpisodeTrash 剧集回收站文档（collection: episodetrash）。
// 被删除或审核拒绝的剧集整体移入本集合（内嵌原 Episode 文档），不再保留在
// episodes 集合中，因此所有公开/个人查询天然不可见；管理员可在后台回收站
// 查看日志并恢复（Restore 移回 episodes，保留 _id 与版本记录）或彻底删除。
type EpisodeTrash struct {
	Episode Episode `bson:",inline"`
	// TrashReason 进入回收站的原因：rejected（审核拒绝）/ deleted（用户删除）。
	TrashReason string `bson:"trashReason" json:"trashReason"`
	// TrashNote 进入回收站时的备注（审核驳回原因 / 删除说明）。
	TrashNote string `bson:"trashNote" json:"trashNote"`
	// TrashBy 操作人（审核管理员 / 删除者）。
	TrashBy *primitive.ObjectID `bson:"trashBy" json:"trashBy"`
	// TrashAt 进入回收站时间。
	TrashAt time.Time `bson:"trashAt" json:"trashAt"`
}

// EpisodeVersion 剧集版本快照（episodeversions 集合，episodeId+version 唯一）。
type EpisodeVersion struct {
	ID            primitive.ObjectID  `bson:"_id,omitempty" json:"_id"`
	EpisodeID     primitive.ObjectID  `bson:"episodeId" json:"episodeId"`
	Version       int                 `bson:"version" json:"version"`
	Data          primitive.M         `bson:"data" json:"data"`
	ChangedBy     *primitive.ObjectID `bson:"changedBy" json:"changedBy"`
	ChangeSummary string              `bson:"changeSummary" json:"changeSummary"`
	CreatedAt     time.Time           `bson:"createdAt" json:"createdAt"`
	// VersionKey 是文档版本键 __v。
	VersionKey int `bson:"__v,omitempty" json:"__v"`
}
