package configs

import (
	"github.com/elastic/go-elasticsearch/v7"
	"github.com/fari-99/go-helper/rabbitmq"
	"github.com/go-redis/cache/v9"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/redis/go-redis/v9"
	"gopkg.in/gomail.v2"
	"gorm.io/gorm"
)

type DI struct {
	DB            *gorm.DB
	RedisSession  redis.UniversalClient
	RedisCache    *cache.Cache
	Queue         *rabbitmq.QueueSetup
	EmailDialler  *gomail.Dialer
	ElasticSearch *elasticsearch.Client
	Telegram      *tgbotapi.BotAPI
}

// DIInit opens the shared connections. Postgres and the session Redis are
// always needed; every outside connection belongs to a module and is opened
// only when that module is listed in ENABLED_MODULES (PRD Appendix B.3), so
// the api starts without Elasticsearch, email or legacy queue settings.
func DIInit() *DI {
	di := &DI{
		DB:           DatabaseBase(PostgresType).GetPostgresConnection(true),
		RedisSession: GetRedis(REDIS_SESSION_PREFIX),
	}

	if ModuleEnabled("elasticsearch") {
		di.ElasticSearch = GetElasticSearch()
	}

	if ModuleEnabled("emails") {
		di.EmailDialler = GetEmail()
	}

	if ModuleEnabled("redis_cache") {
		di.RedisCache = GetRedisCache()
	}

	if ModuleEnabled("rabbitmq_legacy") {
		di.Queue = rabbitmq.NewBaseQueue("", "")
	}

	return di
}

func (di *DI) CloseDI() {
	if di.DB != nil {
		sqlDB, _ := di.DB.DB()
		sqlDB.Close()
	}

	if di.RedisSession != nil {
		di.RedisSession.Close()
	}

	if di.Queue != nil {
		di.Queue.Close()
	}
}
