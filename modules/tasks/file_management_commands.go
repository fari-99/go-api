package tasks

import (
	"context"
	"log"

	"go-api/constant"
	"go-api/modules/configs"
	"go-api/modules/file_managements"
	"go-api/modules/tasks/handlers"

	"github.com/fari-99/go-helper/rabbitmq"
	"github.com/urfave/cli/v3"
)

func (base *BaseCommand) getFileManagementCommands() []*cli.Command {
	command := []*cli.Command{
		{
			Name:        "handler-file-management-event",
			Aliases:     []string{"hfme"},
			Usage:       "handler-file-management-event",
			Description: "Process queued file managements (pdf summary, audio transcription, media transcode, ...)",
			Action: func(ctx context.Context, command *cli.Command) error {
				log.Printf("Handling File Management")
				db := configs.DatabaseBase(configs.MySQLType).GetMysqlConnection(true)
				repo := file_managements.NewRepository(&configs.DI{DB: db})

				baseEvent := handlers.NewBaseEventHandler(db, ctx, command)
				baseEvent.SetFileManagement(handlers.NewFileManagementWorker(repo, file_managements.RegistryFromEnv(repo)))

				queueSetup := rabbitmq.NewBaseQueue("", constant.QueueFileManagement)
				queueSetup.SetupQueue(file_managements.QueueDeclareConfig(), nil)
				queueSetup.AddConsumer(false)
				queueSetup.Consume(baseEvent.FileManagementHandler)

				queueSetup.WaitForSignalAndShutdown()
				return nil
			},
		},
	}

	return command
}
