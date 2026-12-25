// Package nacos wraps the Nacos SDK for fetching application config,
// subscribing to config changes and registering the service instance.
package nacos

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	configclient "github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	namingclient "github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"

	"user-api/internal/config"
)

// NewClients creates the config and naming clients. The bootstrap settings
// (server address, namespace, credentials) come from environment variables.
func NewClients(b config.Bootstrap) (configclient.IConfigClient, namingclient.INamingClient, error) {
	sc, err := serverConfig(b.NacosServer)
	if err != nil {
		return nil, nil, err
	}

	cc, err := clients.NewConfigClient(vo.NacosClientParam{
		ClientConfig:  ptr(clientConfig(b, "/tmp/nacos/config")),
		ServerConfigs: []constant.ServerConfig{sc},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create nacos config client: %w", err)
	}

	nc, err := clients.NewNamingClient(vo.NacosClientParam{
		ClientConfig:  ptr(clientConfig(b, "/tmp/nacos/naming")),
		ServerConfigs: []constant.ServerConfig{sc},
	})
	if err != nil {
		cc.CloseClient()
		return nil, nil, fmt.Errorf("create nacos naming client: %w", err)
	}
	return cc, nc, nil
}

func clientConfig(b config.Bootstrap, logDir string) constant.ClientConfig {
	return constant.ClientConfig{
		NamespaceId:         b.NacosNamespace,
		TimeoutMs:           5000,
		NotLoadCacheAtStart: true,
		LogDir:              logDir,
		CacheDir:            logDir + "/cache",
		LogLevel:            "warn",
		Username:            b.NacosUsername,
		Password:            b.NacosPassword,
		ClientIP:            b.PodIP,
	}
}

// serverConfig parses "host:port" (port defaults to 8848).
func serverConfig(addr string) (constant.ServerConfig, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		// Allow bare host without port.
		host = strings.TrimSpace(addr)
		portStr = "8848"
	}
	if host == "" {
		return constant.ServerConfig{}, fmt.Errorf("invalid NACOS_SERVER %q", addr)
	}
	port, err := strconv.ParseUint(portStr, 10, 64)
	if err != nil || port == 0 {
		return constant.ServerConfig{}, fmt.Errorf("invalid NACOS_SERVER port in %q", addr)
	}
	return constant.ServerConfig{
		Scheme:      "http",
		ContextPath: "/nacos",
		IpAddr:      host,
		Port:        port,
	}, nil
}

// FetchConfig reads the application config from Nacos.
func FetchConfig(cc configclient.IConfigClient, b config.Bootstrap) (string, error) {
	content, err := cc.GetConfig(vo.ConfigParam{
		DataId: b.NacosDataID,
		Group:  b.NacosGroup,
	})
	if err != nil {
		return "", fmt.Errorf("get nacos config %s/%s: %w", b.NacosGroup, b.NacosDataID, err)
	}
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("nacos config %s/%s is empty or does not exist", b.NacosGroup, b.NacosDataID)
	}
	return content, nil
}

// ListenConfig subscribes to config changes and invokes onChange with the new
// content whenever the config is updated in Nacos.
func ListenConfig(cc configclient.IConfigClient, b config.Bootstrap, onChange func(content string)) error {
	return cc.ListenConfig(vo.ConfigParam{
		DataId: b.NacosDataID,
		Group:  b.NacosGroup,
		OnChange: func(namespace, group, dataId, data string) {
			onChange(data)
		},
	})
}

// RegisterInstance registers this pod as an ephemeral instance in Nacos naming.
func RegisterInstance(nc namingclient.INamingClient, b config.Bootstrap, port uint64) error {
	if b.PodIP == "" {
		return errors.New("pod IP is empty; cannot register instance")
	}
	ok, err := nc.RegisterInstance(vo.RegisterInstanceParam{
		Ip:          b.PodIP,
		Port:        port,
		ServiceName: b.ServiceName,
		GroupName:   b.ServiceGroup,
		ClusterName: b.ClusterName,
		Weight:      1,
		Enable:      true,
		Healthy:     true,
		Ephemeral:   true,
		Metadata:    map[string]string{"app": b.ServiceName},
	})
	if err != nil {
		return fmt.Errorf("register instance %s:%d in nacos: %w", b.PodIP, port, err)
	}
	if !ok {
		return fmt.Errorf("nacos rejected registration for %s:%d", b.PodIP, port)
	}
	return nil
}

// DeregisterInstance removes this pod from Nacos naming on shutdown.
func DeregisterInstance(nc namingclient.INamingClient, b config.Bootstrap, port uint64) error {
	ok, err := nc.DeregisterInstance(vo.DeregisterInstanceParam{
		Ip:          b.PodIP,
		Port:        port,
		ServiceName: b.ServiceName,
		GroupName:   b.ServiceGroup,
		Cluster:     b.ClusterName,
		Ephemeral:   true,
	})
	if err != nil {
		return fmt.Errorf("deregister instance %s:%d from nacos: %w", b.PodIP, port, err)
	}
	if !ok {
		return fmt.Errorf("nacos rejected deregistration for %s:%d", b.PodIP, port)
	}
	return nil
}

func ptr[T any](v T) *T { return &v }
