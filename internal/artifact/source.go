package artifact

import "context"

// Source is where a client reads and writes artifacts: this node's Store (Local), or, on a
// phone that runs its tasks on a desktop, that desktop's store over the remote protocol. The
// methods are the Store's, with a context because a Source may be across the network.
type Source interface {
	ArtifactList(ctx context.Context, session string) ([]Meta, error)
	ArtifactContent(ctx context.Context, id string, rev int) (Meta, []byte, error)
	ArtifactCreate(ctx context.Context, n New) (Meta, error)
	ArtifactSave(ctx context.Context, id string, content []byte, parent int, note string) (Meta, error)
	ArtifactRestore(ctx context.Context, id string, rev int) (Meta, error)
	ArtifactDuplicate(ctx context.Context, id string, rev int) (Meta, error)
}

// Local is a Store as a Source.
type Local struct{ *Store }

var _ Source = Local{}

func (l Local) ArtifactList(_ context.Context, session string) ([]Meta, error) {
	return l.List(session)
}
func (l Local) ArtifactContent(_ context.Context, id string, rev int) (Meta, []byte, error) {
	return l.Content(id, rev)
}
func (l Local) ArtifactCreate(_ context.Context, n New) (Meta, error) { return l.Create(n) }
func (l Local) ArtifactSave(_ context.Context, id string, content []byte, parent int, note string) (Meta, error) {
	return l.Save(id, content, parent, note)
}
func (l Local) ArtifactRestore(_ context.Context, id string, rev int) (Meta, error) {
	return l.Restore(id, rev)
}
func (l Local) ArtifactDuplicate(_ context.Context, id string, rev int) (Meta, error) {
	return l.Duplicate(id, rev)
}
