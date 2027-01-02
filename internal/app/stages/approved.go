package stages

import (
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/privguard"
)

// ApprovedImages are the project's approved images as privguard reads them (D-636).
func ApprovedImages(p schema.Project) []privguard.ApprovedImage {
	var out []privguard.ApprovedImage
	for _, a := range p.ApprovedImages {
		out = append(out, privguard.ApprovedImage(a))
	}
	return out
}

// LiveApprovedImages reads the list in force at each scan, so a config reload
// applies without a restart; nil when the config is not live.
func LiveApprovedImages(project func(string) schema.Project, name string) func() []privguard.ApprovedImage {
	if project == nil {
		return nil
	}
	return func() []privguard.ApprovedImage { return ApprovedImages(project(name)) }
}

// LiveCIRows reads the [[ci]] rows in force (D-732), as LiveApprovedImages
// reads the images.
func LiveCIRows(project func(string) schema.Project, name string) func() []schema.CICheck {
	if project == nil {
		return nil
	}
	return func() []schema.CICheck { return project(name).CI }
}
