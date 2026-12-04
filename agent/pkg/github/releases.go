package github

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/google/go-github/v93/github"
	"golang.org/x/oauth2"
)

func newHTTPClient(ctx context.Context, token string) *http.Client {
	if token == "" {
		return http.DefaultClient
	}
	src := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	return oauth2.NewClient(ctx, src)
}

// FindReleases finds the releases from the given repo (slug) and returns a parsed semver.Collection
// where the first item is the highest version as its sorted.
func FindReleases(ctx context.Context, token, slug string, preReleases bool) (semver.Collection, error) {
	hc := newHTTPClient(ctx, token)
	repo := strings.Split(slug, "/")
	if len(repo) != 2 || repo[0] == "" || repo[1] == "" {
		return nil, fmt.Errorf("invalid slug format, expected 'owner/name': %s", slug)
	}

	cli, err := github.NewClient(github.WithHTTPClient(hc))
	if err != nil {
		return nil, fmt.Errorf("creating the GitHub client: %w", err)
	}

	// Get at least 30 releases
	opts := github.ListOptions{PerPage: 30}
	rels, res, err := cli.Repositories.ListReleases(ctx, repo[0], repo[1], &opts)
	if err != nil {
		log.Println("API returned an error response:", err)
		if res != nil && res.StatusCode == 404 {
			// 404 means repository not found or release not found. It's not an error here.
			err = nil
			log.Println("API returned 404. Repository or release not found")
		}
		return nil, err
	}

	var versions semver.Collection
	for _, rel := range rels {
		name := rel.GetName()
		if !strings.HasPrefix(name, "v") {
			continue
		}
		v, err := semver.NewVersion(name)
		if err != nil {
			// A release title that is not a version, like "v2.0.0 - Hotfix", is not ours to sort.
			continue
		}
		if v.Prerelease() == "" || preReleases {
			versions = append(versions, v)
		}
	}
	// Return them reversed sorted so the higher is the first one in the collection!
	sort.Sort(sort.Reverse(versions))
	return versions, nil
}
