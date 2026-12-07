package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hearthos/internal/domain"
)

const (
	defaultUpdateHealthTimeout = 2 * time.Minute
	defaultUpdatePollInterval  = time.Second
)

type updateBackup struct {
	Installation Installation `json:"installation"`
	Compose      []byte       `json:"compose"`
}

func (service *Service) Update(ctx context.Context, slug, image string) (Installation, error) {
	definition, ok := DefinitionFor(slug)
	if !ok {
		return Installation{}, fmt.Errorf("application %q: %w", slug, domain.ErrNotFound)
	}
	if service.compose == nil {
		return Installation{}, publicError("Обновление приложений не настроено", domain.ErrUnavailable)
	}
	service.operationMu.Lock()
	defer service.operationMu.Unlock()

	current, ok := service.storedInstallation(slug)
	if !ok || current.State != StateInstalled {
		return Installation{}, publicError("Сначала установите "+definition.Name, domain.ErrConflict)
	}
	image = strings.TrimSpace(image)
	if image == "" {
		image = definition.Image
	}
	if err := validateUpdateImage(definition.Image, image); err != nil {
		return Installation{}, err
	}
	if image == current.Image {
		return Installation{}, publicError("Эта версия образа уже установлена", domain.ErrConflict)
	}
	container, err := service.client.Inspect(ctx, definition.ContainerName)
	if err != nil {
		return Installation{}, publicError("Не удалось проверить текущий контейнер "+definition.Name, err)
	}
	if !container.Managed || container.Slug != slug || container.Project != definition.Project {
		return Installation{}, publicError("Контейнер не принадлежит этой установке HearthOS", domain.ErrForbidden)
	}
	composePath := filepath.Join(service.appDir(slug), "compose.yaml")
	previousCompose, err := os.ReadFile(composePath)
	if err != nil {
		return Installation{}, publicError("Не удалось сохранить предыдущую Compose-конфигурацию", err)
	}
	backup := updateBackup{Installation: current, Compose: previousCompose}
	if err := service.saveUpdateBackup(slug, backup); err != nil {
		return Installation{}, publicError("Не удалось подготовить откат обновления", err)
	}

	available, err := service.client.ImagePlatformAvailable(ctx, image, service.imageArchitecture())
	if err != nil || !available {
		_ = service.removeUpdateBackup(slug)
		if err != nil {
			return Installation{}, publicError("Не удалось проверить или скачать новый образ "+definition.Name, errors.Join(domain.ErrUnavailable, err))
		}
		return Installation{}, publicError("Новый образ "+definition.Name+" недоступен для Linux/"+service.imageArchitecture(), domain.ErrUnavailable)
	}
	updatedDefinition := definition
	updatedDefinition.Image = image
	contents, err := service.renderCompose(updatedDefinition, current.Params)
	if err != nil {
		_ = service.removeUpdateBackup(slug)
		return Installation{}, fmt.Errorf("render updated Compose file: %w", err)
	}
	if err := writeFileAtomic(composePath, contents, 0o600); err != nil {
		_ = service.removeUpdateBackup(slug)
		return Installation{}, publicError("Не удалось сохранить новую Compose-конфигурацию", err)
	}
	updating := current
	updating.State = StateUpdating
	updating.Image = image
	updating.Message = "Загрузка нового образа и пересоздание контейнера"
	updating.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(updating); err != nil {
		return Installation{}, service.rollbackUpdate(backup, fmt.Errorf("save updating state: %w", err))
	}
	if err := service.compose.Up(ctx, definition.Project, composePath); err != nil {
		return Installation{}, service.rollbackUpdate(backup, publicError("Не удалось запустить новую версию "+definition.Name+". Выполняется откат.", composeError(err)))
	}
	updating.Message = "Проверка состояния новой версии"
	updating.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(updating); err != nil {
		return Installation{}, service.rollbackUpdate(backup, fmt.Errorf("save health-check state: %w", err))
	}
	if err := service.waitForHealthy(ctx, definition, image); err != nil {
		return Installation{}, service.rollbackUpdate(backup, publicError("Новая версия "+definition.Name+" не прошла проверку состояния. Предыдущая конфигурация восстановлена.", err))
	}

	updating.State = StateInstalled
	updating.Message = definition.Name + " обновлён и работает"
	updating.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(updating); err != nil {
		return Installation{}, service.rollbackUpdate(backup, fmt.Errorf("save updated state: %w", err))
	}
	if err := service.removeUpdateBackup(slug); err != nil {
		return Installation{}, publicError("Обновление выполнено, но не удалось удалить временные данные отката", err)
	}
	updating.Params.ClaimToken = ""
	return updating, nil
}

func (service *Service) storedInstallation(slug string) (Installation, bool) {
	service.installationMu.RLock()
	defer service.installationMu.RUnlock()
	item, ok := service.installations[slug]
	return item, ok
}

func validateUpdateImage(current, updated string) error {
	currentRepository, currentTag := splitImageTag(current)
	updatedRepository, updatedTag := splitImageTag(updated)
	if updatedRepository == "" || updatedTag == "" || currentRepository != updatedRepository || strings.ContainsAny(updated, " \t\r\n@") {
		return publicError("Разрешён только другой тег образа "+currentRepository, domain.ErrValidation)
	}
	if currentTag == updatedTag {
		return publicError("Эта версия образа уже установлена", domain.ErrConflict)
	}
	return nil
}

func splitImageTag(image string) (string, string) {
	separator := strings.LastIndex(image, ":")
	if separator < 0 || strings.Contains(image[separator+1:], "/") {
		return image, ""
	}
	return image[:separator], image[separator+1:]
}

func (service *Service) waitForHealthy(ctx context.Context, definition Definition, image string) error {
	timeout := service.updateHealthTimeout
	if timeout <= 0 {
		timeout = defaultUpdateHealthTimeout
	}
	interval := service.updatePollInterval
	if interval <= 0 {
		interval = defaultUpdatePollInterval
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		container, err := service.client.Inspect(ctx, definition.ContainerName)
		if err == nil && container.Managed && container.Slug == definition.Slug && container.Project == definition.Project && container.Image == image && container.State == "running" {
			switch container.Health {
			case "", "healthy":
				return nil
			case "unhealthy":
				return fmt.Errorf("container is unhealthy: %w", domain.ErrUnavailable)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("application health verification: %w", errors.Join(ctx.Err(), domain.ErrUnavailable))
		case <-ticker.C:
		}
	}
}

func (service *Service) rollbackUpdate(backup updateBackup, cause error) error {
	item := backup.Installation
	ctx, cancel := context.WithTimeout(context.Background(), defaultUpdateHealthTimeout+30*time.Second)
	defer cancel()
	composePath := filepath.Join(service.appDir(item.Slug), "compose.yaml")
	rollbackErr := writeFileAtomic(composePath, backup.Compose, 0o600)
	definition, _ := DefinitionFor(item.Slug)
	if rollbackErr == nil {
		rollbackErr = service.compose.Up(ctx, item.Project, composePath)
	}
	if rollbackErr == nil {
		rollbackErr = service.waitForHealthy(ctx, definition, item.Image)
	}
	if rollbackErr != nil {
		item.State = StateFailed
		item.Message = "Обновление и автоматический откат не выполнены. Предыдущая Compose-конфигурация сохранена."
		cause = errors.Join(cause, fmt.Errorf("rollback update: %w", rollbackErr))
	} else {
		item.State = StateInstalled
		item.Message = "Обновление не выполнено. Предыдущая рабочая конфигурация восстановлена."
	}
	item.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(item); err != nil {
		cause = errors.Join(cause, fmt.Errorf("save rollback state: %w", err))
	}
	if rollbackErr == nil {
		if err := service.removeUpdateBackup(item.Slug); err != nil {
			cause = errors.Join(cause, err)
		}
	}
	return cause
}

func (service *Service) recoverInterruptedUpdate(item Installation) Installation {
	contents, err := os.ReadFile(service.updateBackupPath(item.Slug))
	if err != nil {
		item.State = StateFailed
		item.Message = "Обновление прервано перезапуском, а данные отката недоступны. Проверьте приложение."
		item.UpdatedAt = time.Now().UTC()
		_ = service.saveInstallation(item)
		return item
	}
	var backup updateBackup
	if err := json.Unmarshal(contents, &backup); err != nil {
		item.State = StateFailed
		item.Message = "Обновление прервано перезапуском, а данные отката повреждены. Проверьте приложение."
		item.UpdatedAt = time.Now().UTC()
		_ = service.saveInstallation(item)
		return item
	}
	_ = service.rollbackUpdate(backup, errors.New("update interrupted by restart"))
	recovered, _ := service.storedInstallation(item.Slug)
	return recovered
}

func (service *Service) saveUpdateBackup(slug string, backup updateBackup) error {
	contents, err := json.Marshal(backup)
	if err != nil {
		return err
	}
	return writeFileAtomic(service.updateBackupPath(slug), contents, 0o600)
}

func (service *Service) removeUpdateBackup(slug string) error {
	if err := os.Remove(service.updateBackupPath(slug)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove update backup: %w", err)
	}
	return nil
}

func (service *Service) updateBackupPath(slug string) string {
	return filepath.Join(service.appDir(slug), "update-backup.json")
}
