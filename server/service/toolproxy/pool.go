package toolproxy

import (
	"context"
	"errors"
	"net/http"
	"sync"
)

type Target struct {
	Inode                                         uint64
	Run                                           string
	Instance, Owner, Workspace                    uint
	Kind, Directory, Container, Boot, User, Mount string
}

type Service struct {
	http.Handler
	Ready func(context.Context) bool
	Stop  func(context.Context) error
	Done  <-chan struct{}
}

type slot struct {
	sync.Mutex
	target  Target
	service *Service
}

// Pool serializes starts and stops per tool and instance. Never replace a live
// service on a transient health failure: an executing kernel may still exist.
type Pool struct{ slots sync.Map }

func (p *Pool) get(t Target) *slot {
	s, _ := p.slots.LoadOrStore(struct {
		kind string
		id   uint
	}{t.Kind, t.Instance}, &slot{})
	return s.(*slot)
}

func (p *Pool) Open(ctx context.Context, t Target, launch func(context.Context) (*Service, error)) (*Service, error) {
	s := p.get(t)
	s.Lock()
	defer s.Unlock()
	if s.service != nil {
		select {
		case <-s.service.Done:
			s.service = nil
		default:
			if s.target == t {
				if !s.service.Ready(ctx) {
					return nil, errors.New("服务状态未知，请重试或保存后停止服务")
				}
				return s.service, nil
			}
			if t.Kind != "tensorboard" || t.Owner != s.target.Owner || t.Workspace != s.target.Workspace {
				return nil, errors.New("已有其他目录或批次的服务，请先停止原服务")
			}
			// TensorBoard is a viewer. Wait for the old process to exit before
			// launching another one, so its grants cannot follow the switch.
			if err := s.service.Stop(ctx); err != nil {
				return nil, err
			}
			s.service = nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	service, err := launch(ctx)
	if err != nil {
		return nil, err
	}
	s.target, s.service = t, service
	return service, nil
}

func (p *Pool) Stop(ctx context.Context, t Target) error {
	s := p.get(t)
	s.Lock()
	defer s.Unlock()
	if s.service == nil {
		return nil
	}
	if t.Kind == "tensorboard" && t.Directory == "/data" && t.Inode == 0 {
		t.Directory, t.Inode = s.target.Directory, s.target.Inode
	}
	if s.target != t {
		return errors.New("服务目录或实例批次已变化，请核对后重试")
	}
	if err := s.service.Stop(ctx); err != nil {
		return err
	}
	s.service = nil
	return nil
}
