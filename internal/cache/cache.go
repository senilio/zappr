package cache

import (
	"errors"

	"github.com/senilio/zappr/internal/model"
)

var ErrNotFound = errors.New("not found")

type Store interface {
	Put(model.PullRequest) error
	Get(repo string, number int) (model.PullRequest, error)
	Delete(repo string, number int) error
	List() ([]model.PullRequest, error)
	ListRepo(repo string) ([]model.PullRequest, error)
	PruneRepo(repo string, openNumbers map[int]bool) error
	SetSkip(repo string, number int, skipped bool) error
	Clear() error
	Path() string
}
