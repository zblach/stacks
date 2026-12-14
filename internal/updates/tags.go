package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ListTags lists a public repository's tags with the registry v2 API, anonymously:
// GET /v2/<repo>/tags/list, answering a Bearer challenge with an anonymous token
// and following Link pagination. Enough for Docker Hub, ghcr.io, lscr.io and quay.io
// without pulling in a registry client and its docker/cli dependency tree.
func ListTags(ctx context.Context, client *http.Client, image string) ([]string, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	host, repo := registryRepo(image)
	next := "https://" + host + "/v2/" + repo + "/tags/list?n=1000"
	token := ""
	var tags []string
	for pages := 0; next != "" && pages < 50; pages++ {
		resp, err := get(ctx, client, next, token)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && token == "" {
			ch := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if token, err = anonToken(ctx, client, ch, repo); err != nil {
				return nil, err
			}
			pages--
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("%s: %s", host+"/"+repo, resp.Status)
		}
		var body struct {
			Tags []string `json:"tags"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		tags = append(tags, body.Tags...)
		next = nextLink(next, resp.Header.Get("Link"))
	}
	return tags, nil
}

func get(ctx context.Context, c *http.Client, u, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.Do(req)
}

// registryRepo maps an image reference to its registry host and repository path,
// the way docker does: no host means Docker Hub, and a bare name is library/name.
func registryRepo(image string) (host, repo string) {
	repo, _, _ = SplitTag(image)
	first, rest, ok := strings.Cut(repo, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, repo = first, rest
	} else {
		host = "registry-1.docker.io"
		if !ok {
			repo = "library/" + repo
		}
	}
	if host == "docker.io" || host == "index.docker.io" {
		host = "registry-1.docker.io"
	}
	return host, repo
}

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

func anonToken(ctx context.Context, c *http.Client, challenge, repo string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return "", errors.New("registry wants credentials (" + strings.SplitN(challenge, " ", 2)[0] + "); private images aren't supported")
	}
	p := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		p[strings.ToLower(m[1])] = m[2]
	}
	if p["realm"] == "" {
		return "", errors.New("registry challenge has no realm")
	}
	q := url.Values{}
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	scope := p["scope"]
	if scope == "" {
		scope = "repository:" + repo + ":pull"
	}
	q.Set("scope", scope)
	resp, err := get(ctx, c, p["realm"]+"?"+q.Encode(), "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token: %s", resp.Status)
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return "", err
	}
	if t.Token != "" {
		return t.Token, nil
	}
	return t.AccessToken, nil
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="?next"?`)

func nextLink(cur, header string) string {
	m := linkNext.FindStringSubmatch(header)
	if m == nil {
		return ""
	}
	base, err := url.Parse(cur)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(m[1])
	if err != nil {
		return ""
	}
	return base.ResolveReference(ref).String()
}
