package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"hearthos/internal/docker"
	"hearthos/internal/server"

	"github.com/shirou/gopsutil/v4/disk"
)

const minimumSetupFreeBytes = 100 << 20

func newSetupChecker(client docker.Client, dataDir string) server.SetupChecker {
	return server.SetupCheckerFunc(func(ctx context.Context) []server.SetupCheck {
		checks := make([]server.SetupCheck, 0, 3)
		dockerContext, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := client.List(dockerContext)
		cancel()
		check := server.SetupCheck{Name: "Доступ к Docker", OK: err == nil, Detail: "Docker отвечает, приложения можно устанавливать."}
		if err != nil {
			check.Detail = "Docker недоступен. Проверьте Docker Desktop и права на сокет; настройку доступа можно продолжить."
		}
		checks = append(checks, check)

		usage, err := disk.Usage(dataDir)
		spaceCheck := server.SetupCheck{Name: "Свободное место", OK: err == nil && usage.Free >= minimumSetupFreeBytes}
		if err != nil {
			spaceCheck.Detail = "Не удалось определить свободное место."
		} else {
			spaceCheck.Detail = fmt.Sprintf("Свободно %.1f ГБ; требуется не менее 100 МБ.", float64(usage.Free)/(1<<30))
			if usage.Free < minimumSetupFreeBytes {
				spaceCheck.Detail = "Свободного места меньше 100 МБ. Освободите диск перед установкой приложений."
			}
		}
		checks = append(checks, spaceCheck)

		writableCheck := server.SetupCheck{Name: "Каталог данных", OK: false, Detail: "Каталог данных недоступен для записи."}
		if err := os.MkdirAll(dataDir, 0o700); err == nil {
			temporary, createErr := os.CreateTemp(dataDir, ".setup-check-*.tmp")
			if createErr == nil {
				name := temporary.Name()
				if closeErr := temporary.Close(); closeErr == nil {
					writableCheck.OK = true
					writableCheck.Detail = "Конфигурацию, сессии и настройки можно сохранять локально."
				}
				_ = os.Remove(name)
			}
		}
		checks = append(checks, writableCheck)
		return checks
	})
}
