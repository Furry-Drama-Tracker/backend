package repository

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/Furry-Drama-Tracker/backend/internal/model"
)

// SingleEpisodeRepo 单集仓储（singleepisodes 集合）。
type SingleEpisodeRepo struct{ coll *mongo.Collection }

// NewSingleEpisodeRepo 构造单集仓储。
func NewSingleEpisodeRepo(coll *mongo.Collection) *SingleEpisodeRepo {
	return &SingleEpisodeRepo{coll: coll}
}

// FindByEpisode 查询剧集全部单集，按 episodeNumber 升序（剧集详情端点使用）。
func (r *SingleEpisodeRepo) FindByEpisode(ctx context.Context, episodeID any) ([]model.SingleEpisode, error) {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	cur, err := r.coll.Find(ctx, bson.M{"episodeId": ToObjectID(episodeID)},
		options.Find().SetSort(bson.D{{Key: "episodeNumber", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var list []model.SingleEpisode
	if err := cur.All(ctx, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// FindByID 按 ID 查单集。
func (r *SingleEpisodeRepo) FindByID(ctx context.Context, id any) (*model.SingleEpisode, error) {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	s := &model.SingleEpisode{}
	err := r.coll.FindOne(ctx, bson.M{"_id": ToObjectID(id)}).Decode(s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	return s, err
}

// ExistsNumber 判断同一剧集下是否已存在该集号的单集。
// episodeNumber 是详情页唯一的排序键（FindByEpisode 只按它升序），
// 同号会让顺序不确定，因此按号唯一、不区分标签（审计 FDT-06）。
// excludeID 非空时排除自身。
func (r *SingleEpisodeRepo) ExistsNumber(ctx context.Context, episodeID any, number int, excludeID any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	filter := bson.M{
		"episodeId":     ToObjectID(episodeID),
		"episodeNumber": number,
	}
	if excludeID != nil {
		filter["_id"] = bson.M{"$ne": ToObjectID(excludeID)}
	}
	n, err := r.coll.CountDocuments(ctx, filter, options.Count().SetLimit(1))
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// Create 插入单集；补 _id/__v 默认值（与既有集合文档的默认值形态一致）。
func (r *SingleEpisodeRepo) Create(ctx context.Context, s *model.SingleEpisode) error {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	if s.ID.IsZero() {
		s.ID = primitive.NewObjectID()
	}
	_, err := r.coll.InsertOne(ctx, s)
	return err
}

// FindOneAndUpdate 按 ID 更新并返回更新后的文档。
func (r *SingleEpisodeRepo) FindOneAndUpdate(ctx context.Context, id any, update bson.M) (*model.SingleEpisode, error) {
	return r.updateMatching(ctx, bson.M{"_id": ToObjectID(id)}, update)
}

// UpdateWithReviewCheck prevents a concurrent decision or replacement from overwriting a newer draft.
func (r *SingleEpisodeRepo) UpdateWithReviewCheck(ctx context.Context, old *model.SingleEpisode, update bson.M) (*model.SingleEpisode, error) {
	filter := bson.M{"_id": old.ID, "linkReview": nil}
	if old.LinkReview != nil {
		filter = bson.M{"_id": old.ID, "linkReview.revision": old.LinkReview.Revision, "linkReview.status": old.LinkReview.Status}
	}
	return r.updateMatching(ctx, filter, update)
}

func (r *SingleEpisodeRepo) updateMatching(ctx context.Context, filter, update bson.M) (*model.SingleEpisode, error) {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	s := &model.SingleEpisode{}
	err := r.coll.FindOneAndUpdate(ctx, filter, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	return s, err
}

// IncViews 单集浏览量 +1 并返回更新后的文档（PUT /single/:id/view 使用）。
func (r *SingleEpisodeRepo) IncViews(ctx context.Context, id any) (*model.SingleEpisode, error) {
	return r.FindOneAndUpdate(ctx, id, bson.M{"$inc": bson.M{"views": 1}})
}

// FindOneAndDelete 按 ID 删除并返回被删文档。
func (r *SingleEpisodeRepo) FindOneAndDelete(ctx context.Context, id any) (*model.SingleEpisode, error) {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	s := &model.SingleEpisode{}
	err := r.coll.FindOneAndDelete(ctx, bson.M{"_id": ToObjectID(id)}).Decode(s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	return s, err
}

// DeleteByEpisode 删除某剧集全部单集（删除剧集时清理 episodeId 关联）。
func (r *SingleEpisodeRepo) DeleteByEpisode(ctx context.Context, episodeID any) error {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	_, err := r.coll.DeleteMany(ctx, bson.M{"episodeId": ToObjectID(episodeID)})
	return err
}

// PendingSingleLinks excludes series in the trash and returns only review fields.
func (r *SingleEpisodeRepo) PendingSingleLinks(ctx context.Context, skip, limit int) ([]bson.M, int, error) {
	ctx, cancel := context.WithTimeout(ctx, contextTimeout)
	defer cancel()
	cur, err := r.coll.Aggregate(ctx, []bson.M{
		{"$match": bson.M{"linkReview.status": "pending"}},
		{"$sort": bson.M{"linkReview.revision": 1}},
		{"$lookup": bson.M{"from": "episodes", "localField": "episodeId", "foreignField": "_id", "as": "series"}},
		{"$unwind": "$series"},
		{"$project": bson.M{"seriesTitle": "$series.title", "episodeNumber": 1, "episodeLabel": 1, "title": 1, "platformLinks": 1, "coverImage": 1, "linkReview": 1}},
		{"$facet": bson.M{"list": []bson.M{{"$skip": skip}, {"$limit": limit}}, "count": []bson.M{{"$count": "total"}}}},
	})
	if err != nil {
		return nil, 0, err
	}
	defer cur.Close(ctx)
	var results []struct {
		List  []bson.M
		Count []struct{ Total int }
	}
	if err = cur.All(ctx, &results); err != nil {
		return nil, 0, err
	}
	if len(results) == 0 || len(results[0].Count) == 0 {
		return []bson.M{}, 0, nil
	}
	return results[0].List, results[0].Count[0].Total, nil
}
