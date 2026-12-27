// Package engine centralizes the Docker operations shared by the compute services.
package engine

import (
	"context"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type Client struct{ *client.Client }

func New(opts ...client.Opt) (*Client, error) {
	c, err := client.New(opts...)
	if err != nil {
		return nil, err
	}
	return &Client{c}, nil
}

// Inspect avoids the cost of measuring filesystem size on routine checks.
func (c *Client) Inspect(ctx context.Context, id string) (container.InspectResponse, error) {
	result, err := c.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	return result.Container, err
}

func (c *Client) Stop(ctx context.Context, id string, options client.ContainerStopOptions) error {
	_, err := c.ContainerStop(ctx, id, options)
	return err
}

func (c *Client) Remove(ctx context.Context, id string, options client.ContainerRemoveOptions) error {
	_, err := c.ContainerRemove(ctx, id, options)
	return err
}
