// Command badplugin is a plugin that misbehaves, for the tests of the host
// (the mode is set at build time: -ldflags "-X main.mode=…"):
//
//	good          behaves (as the plugin "test.bad", version 1.0.0)
//	wrongsecret   answers the handshake with another start secret
//	wrongid       says it is another plugin
//	wrongmanifest was built with another manifest
//	silent        never answers the handshake
//	crash         ends shortly after Start
//	hang          stops answering Ping
//	nostart       fails Start
//	http          answers HTTP calls; the path names the misbehaviour:
//	              setcookie, location, big, nohead, slow, echo
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

var mode = "good"

// Manifest is what the tests give the host as the installed manifest.
const Manifest = "test manifest of test.bad"

type bad struct {
	pluginv1.UnimplementedPluginServer
	hung atomic.Bool
}

func (b *bad) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	switch mode {
	case "crash":
		go func() { time.Sleep(300 * time.Millisecond); os.Exit(3) }()
	case "nostart":
		return nil, errors.New("cannot start")
	case "hang":
		b.hung.Store(true)
	}
	return &pluginv1.StartResponse{}, nil
}

func (b *bad) Ping(ctx context.Context, _ *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	if b.hung.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

// HandleHTTP misbehaves as the path says (mode "http").
func (b *bad) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	first, err := s.Recv()
	if err != nil {
		return err
	}
	head := first.GetHead()
	var body []byte
	for {
		part, err := s.Recv()
		if err != nil {
			break
		}
		body = append(body, part.GetBody().GetData()...)
	}
	send := func(status int32, h map[string]string, data []byte) error {
		if err := s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Head{Head: &pluginv1.HttpResponseHead{Status: status, Headers: h}}}); err != nil {
			return err
		}
		if data != nil {
			return s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Body{Body: &pluginv1.Chunk{Data: data}}})
		}
		return nil
	}
	switch head.GetPath() {
	case "setcookie":
		return send(200, map[string]string{"Set-Cookie": "a=b"}, []byte("x"))
	case "location":
		return send(302, map[string]string{"Location": "https://evil.example.com/"}, nil)
	case "big":
		return send(200, map[string]string{"Content-Type": "text/plain"}, make([]byte, 200<<10))
	case "nohead":
		return s.Send(&pluginv1.HttpResponsePart{Part: &pluginv1.HttpResponsePart_Body{Body: &pluginv1.Chunk{Data: []byte("x")}}})
	case "slow":
		<-s.Context().Done()
		return s.Context().Err()
	}
	// echo: what reached the plugin
	out, _ := json.Marshal(map[string]any{"headers": head.GetHeaders(), "body": string(body), "token": head.GetContext().GetCallToken() != "",
		"user": head.GetContext().GetPrincipal().GetPerson().GetUsername(), "query": head.GetQuery()})
	return send(200, map[string]string{"Content-Type": "application/json"}, out)
}

func (b *bad) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	return &pluginv1.StopResponse{}, nil
}

func main() {
	info := plugin.Info{ID: "test.bad", Version: "1.0.0", Manifest: []byte(Manifest)}
	switch mode {
	case "good", "crash", "hang", "nostart", "http":
		if err := plugin.Serve(info, func(*plugin.Host) pluginv1.PluginServer { return &bad{} }); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	case "silent":
		time.Sleep(time.Hour)
		return
	}
	// a handshake with something wrong in it
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	var start plugin.StartMessage
	_ = json.Unmarshal(line, &start)
	sum := sha256.Sum256(info.Manifest)
	req := &pluginv1.HelloRequest{Protocols: []string{plugin.Protocol}, Transport: plugin.Transport, StartSecret: start.StartSecret,
		PluginId: info.ID, PluginVersion: info.Version, ManifestSha256: sum[:]}
	switch mode {
	case "wrongsecret":
		req.StartSecret = "0000"
	case "wrongid":
		req.PluginId = "test.other"
	case "wrongmanifest":
		other := sha256.Sum256([]byte("another manifest"))
		req.ManifestSha256 = other[:]
	}
	conn, err := grpc.NewClient("unix://"+start.HostSocket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		os.Exit(1)
	}
	_, err = pluginv1.NewHostClient(conn).Hello(context.Background(), req)
	fmt.Fprintln(os.Stderr, "hello:", err)
	time.Sleep(time.Hour)
}
