// Copyright 2017 Google Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package grpcservice

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	log "github.com/golang/glog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/google/fleetspeak/fleetspeak/src/common/anypbtest"
	"github.com/google/fleetspeak/fleetspeak/src/server/sertesting"
	"github.com/google/fleetspeak/fleetspeak/src/server/service"

	fspb "github.com/google/fleetspeak/fleetspeak/src/common/proto/fleetspeak"
	ggrpc "github.com/google/fleetspeak/fleetspeak/src/server/grpcservice/proto/fleetspeak_grpcservice"
	gpb "github.com/google/fleetspeak/fleetspeak/src/server/grpcservice/proto/fleetspeak_grpcservice"
	spb "github.com/google/fleetspeak/fleetspeak/src/server/proto/fleetspeak_server"
)

type trivialProcessorServer struct {
	ggrpc.UnimplementedProcessorServer

	msgs chan *fspb.Message
}

func (s *trivialProcessorServer) Process(ctx context.Context, m *fspb.Message) (*fspb.EmptyMessage, error) {
	s.msgs <- m
	return &fspb.EmptyMessage{}, nil
}

func startServer() (msgs <-chan *fspb.Message, addr string, fin func()) {
	s := trivialProcessorServer{
		msgs: make(chan *fspb.Message, 1),
	}
	l, err := net.Listen("tcp", "localhost:")
	if err != nil {
		log.Fatal(err)
	}

	gs := grpc.NewServer()
	ggrpc.RegisterProcessorServer(gs, &s)
	go gs.Serve(l)

	return s.msgs, l.Addr().String(), gs.Stop
}

func TestNewUpdate(t *testing.T) {
	msgs1, addr1, fin1 := startServer()
	defer fin1()

	con1, err := grpc.DialContext(context.Background(), addr1, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	svc := NewGRPCService(con1)
	sctx := sertesting.FakeContext{}
	svc.Start(&sctx)
	defer svc.Stop()

	if err := svc.ProcessMessage(context.Background(), &fspb.Message{
		MessageType: "Test Message 1",
	}); err != nil {
		t.Errorf("ProcessMessages returned error: %v", err)
	}
	m := <-msgs1
	if m.MessageType != "Test Message 1" {
		t.Errorf("Expected Test Message 1, got: %v", m)
	}

	// setting a nil should cause temp errors
	svc.Update(nil)
	if err := svc.ProcessMessage(context.Background(), &fspb.Message{
		MessageType: "Test Message 2",
	}); err == nil || !service.IsTemporary(err) {
		t.Errorf("Expected TemporaryError from ProcessMessages, got: %v", err)
	}

	msgs2, addr2, fin2 := startServer()
	defer fin2()
	con2, err := grpc.DialContext(context.Background(), addr2, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	svc.Update(con2)

	if err := svc.ProcessMessage(context.Background(), &fspb.Message{
		MessageType: "Test Message 3",
	}); err != nil {
		t.Errorf("ProcessMessages returned error: %v", err)
	}
	m = <-msgs2
	if m.MessageType != "Test Message 3" {
		t.Errorf("Expected Test Message 3, got: %v", m)
	}

	// Should be fine to Stop when con is nil.
	svc.Update(nil)
}

func TestFactory(t *testing.T) {
	msgs, addr, fin := startServer()
	defer fin()

	svc, err := Factory(&spb.ServiceConfig{
		Config: anypbtest.New(t, &gpb.Config{
			Target:   addr,
			Insecure: true,
		}),
	})
	if err != nil {
		t.Fatalf("Unable to create service: %v", err)
	}

	sctx := sertesting.FakeContext{}
	svc.Start(&sctx)

	if err := svc.ProcessMessage(context.Background(), &fspb.Message{
		MessageType: "Test Message",
	}); err != nil {
		t.Errorf("ProcessMessages returned error: %v", err)
	}
	svc.Stop()

	m := <-msgs
	if m.MessageType != "Test Message" {
		t.Errorf("Expected Test Message, got: %v", m)
	}
}

type funcProcessorServer struct {
	ggrpc.UnimplementedProcessorServer

	fn func(context.Context, *fspb.Message) error
}

func (s *funcProcessorServer) Process(ctx context.Context, m *fspb.Message) (*fspb.EmptyMessage, error) {
	return &fspb.EmptyMessage{}, s.fn(ctx, m)
}

func startFuncServer(t *testing.T, fn func(context.Context, *fspb.Message) error) (*GRPCService, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "localhost:")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	ggrpc.RegisterProcessorServer(gs, &funcProcessorServer{fn: fn})
	go gs.Serve(l)

	con, err := grpc.DialContext(context.Background(), l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		gs.Stop()
		t.Fatal(err)
	}
	svc := NewGRPCService(con)
	sctx := sertesting.FakeContext{}
	svc.Start(&sctx)
	return svc, func() {
		svc.Stop()
		gs.Stop()
	}
}

func TestProcessMessagePermanentErrorDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	svc, cleanup := startFuncServer(t, func(ctx context.Context, m *fspb.Message) error {
		calls.Add(1)
		return status.Error(codes.AlreadyExists, "permanent failure")
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := svc.ProcessMessage(ctx, &fspb.Message{MessageType: "Test"})
	if err == nil {
		t.Fatalf("ProcessMessage() = nil, want error with code %v", codes.AlreadyExists)
	}
	if service.IsTemporary(err) {
		t.Errorf("service.IsTemporary(%v) = true, want false", err)
	}
	if got := status.Code(err); got != codes.AlreadyExists {
		t.Errorf("status.Code(%v) = %v, want %v", err, got, codes.AlreadyExists)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("Process called %d times, want 1", got)
	}
}

func TestProcessMessageTemporaryErrorReturnsTemporaryOnContextDone(t *testing.T) {
	var calls atomic.Int32
	svc, cleanup := startFuncServer(t, func(reqCtx context.Context, m *fspb.Message) error {
		calls.Add(1)
		return status.Error(codes.Unavailable, "temporary failure")
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := svc.ProcessMessage(ctx, &fspb.Message{MessageType: "Test"})
	if err == nil || !service.IsTemporary(err) {
		t.Fatalf("ProcessMessage() = %v, want TemporaryError", err)
	}
	te, ok := err.(service.TemporaryError)
	if !ok {
		t.Fatalf("ProcessMessage() error type = %T, want service.TemporaryError", err)
	}
	if got := status.Code(te.E); got != codes.Unavailable {
		t.Errorf("status.Code(%v) = %v, want %v", te.E, got, codes.Unavailable)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("Process called %d times, want 1", got)
	}
}

func TestProcessMessageTemporaryErrorRetriesAndSucceeds(t *testing.T) {
	var calls atomic.Int32
	svc, cleanup := startFuncServer(t, func(ctx context.Context, m *fspb.Message) error {
		if calls.Add(1) == 1 {
			return status.Error(codes.Unavailable, "transient failure")
		}
		return nil
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := svc.ProcessMessage(ctx, &fspb.Message{MessageType: "Test"}); err != nil {
		t.Errorf("ProcessMessage() = %v, want nil", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("Process called %d times, want 2", got)
	}
}
