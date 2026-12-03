package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type client struct {
	endpoint string
	token    string
}

func main() {
	endpoint := flag.String("endpoint", envOr("ECS_ENDPOINT", "http://localhost:8080"), "API endpoint")
	token := flag.String("token", os.Getenv("ECS_TOKEN"), "API credentials as keyID:secret")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	if *token == "" {
		fail("missing credentials: set ECS_TOKEN or pass -token keyID:secret")
	}

	c := &client{endpoint: strings.TrimRight(*endpoint, "/"), token: *token}

	var err error
	switch args[0] {
	case "register":
		err = c.register(args[1:])
	case "services":
		err = c.get("/v1/services")
	case "service":
		err = c.describeService(args[1:])
	case "create-service":
		err = c.createService(args[1:])
	case "scale":
		err = c.scale(args[1:])
	case "tasks":
		err = c.get("/v1/tasks")
	case "events":
		err = c.get("/v1/events")
	case "task-definitions":
		err = c.get("/v1/task-definitions")
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fail(err.Error())
	}
}

func (c *client) register(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: ecsctl register <task-definition.json>")
	}
	body, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	return c.do(http.MethodPost, "/v1/task-definitions", body)
}

func (c *client) createService(args []string) error {
	fs := flag.NewFlagSet("create-service", flag.ExitOnError)
	name := fs.String("name", "", "service name")
	def := fs.String("task-definition", "", "task definition id")
	count := fs.Int("desired", 1, "desired count")
	fs.Parse(args)

	if *name == "" || *def == "" {
		return fmt.Errorf("usage: ecsctl create-service -name NAME -task-definition ID [-desired N]")
	}
	body, _ := json.Marshal(map[string]any{
		"name": *name, "taskDefinitionId": *def, "desiredCount": *count,
	})
	return c.do(http.MethodPost, "/v1/services", body)
}

func (c *client) scale(args []string) error {
	fs := flag.NewFlagSet("scale", flag.ExitOnError)
	id := fs.String("service", "", "service id")
	count := fs.Int("desired", -1, "desired count")
	fs.Parse(args)

	if *id == "" || *count < 0 {
		return fmt.Errorf("usage: ecsctl scale -service ID -desired N")
	}
	body, _ := json.Marshal(map[string]any{"desiredCount": *count})
	return c.do(http.MethodPatch, "/v1/services/"+*id, body)
}

func (c *client) describeService(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: ecsctl service <service-id>")
	}
	return c.get("/v1/services/" + args[0])
}

func (c *client) get(path string) error { return c.do(http.MethodGet, path, nil) }

func (c *client) do(method, path string, body []byte) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.endpoint+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if len(raw) > 0 {
		var pretty bytes.Buffer
		if json.Indent(&pretty, raw, "", "  ") == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Println(string(raw))
		}
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("request failed: %s", resp.Status)
	}
	return nil
}

func usage() {
	fmt.Fprint(os.Stderr, `ecsctl — control plane CLI

  ecsctl register <task-definition.json>
  ecsctl task-definitions
  ecsctl create-service -name NAME -task-definition ID [-desired N]
  ecsctl services
  ecsctl service <service-id>
  ecsctl scale -service ID -desired N
  ecsctl tasks
  ecsctl events

Credentials come from ECS_TOKEN (keyID:secret) or -token.
Endpoint comes from ECS_ENDPOINT or -endpoint.
`)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "error: "+msg)
	os.Exit(1)
}
