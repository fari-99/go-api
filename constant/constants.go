package constant

const UserTypeCustomer = 1
const UserTypeSeller = 2

const StatusActive = 99
const StatusActiveName = "active"
const StatusNonActive = 98
const StatusNonActiveName = "not-active"
const StatusDeleted = 97
const StatusDeletedName = "deleted"

const SuccessCode = 200
const ErrorDataCode = 400
const InternalErrorCode = 500

const TransactionNew = 1
const TransactionOnProgress = 2
const TransactionDone = 3
const TransactionComplete = 4
const TransactionDelete = 5

const NotificationTypeEmail = 1
const NotificationTypeTelegram = 2
const NotificationTypeWhatsapp = 3
const NotificationTypeSMS = 4
const NotificationTypePushNotification = 5

const UserCodesNew = 0
const UserCodesUsed = 1

const FileManagementNew = 1
const FileManagementOnProgress = 2
const FileManagementFailed = 3
const FileManagementCancelled = 4
const FileManagementCompleted = 5

// Storage visibility, stored in storages.visibility. Set from the file type on upload (see
// fileTypeRules in modules/storages/file_types.go); only private <-> shared changes afterwards.
const (
	VisibilityPrivate  = "private"  // owner only
	VisibilityShared   = "shared"   // owner, plus logged-in users holding the share link
	VisibilityInternal = "internal" // any logged-in user
	VisibilityPublic   = "public"   // anyone, no login
)
