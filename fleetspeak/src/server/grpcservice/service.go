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

// Package grpcservice defines a service.Service which passes all received messages to
// a destination host using grpc.
package grpcservice

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/google/fleetspeak/fleetspeak/src/server/service"

	fspb "github.com/google/fleetspeak/fleetspeak/src/common/proto/fleetspeak"
	ggrpc "github.com/google/fleetspeak/fleetspeak/src/server/grpcservice/proto/fleetspeak_grpcservice"
	gpb "github.com/google/fleetspeak/fleetspeak/src/server/grpcservice/proto/fleetspeak_grpcservice"
	spb "github.com/google/fleetspeak/fleetspeak/src/server/proto/fleetspeak_server"
)

// GRPCService is a service.Service which forwards all received
// messages to an implementation of ggrpc.Processor.
type GRPCService struct {
	conn   *grpc.ClientConn
	client ggrpc.ProcessorClient
	l      sync.RWMutex
}

// NewGRPCService returns a service.Service which forwards received
// messages to c. Implementations which wish to implement transport
// security or otherwise control the connection used should define a
// service.Factory based on this.
func NewGRPCService(c *grpc.ClientConn) *GRPCService {
	ret := &GRPCService{
		conn: c,
	}
	if c != nil {
		ret.client = ggrpc.NewProcessorClient(c)
	}
	return ret
}

func (s *GRPCService) Start(sctx service.Context) error {
	return nil
}

func (s *GRPCService) Stop() error {
	s.l.Lock()
	defer s.l.Unlock()

	if s.conn != nil {
		s.conn.Close()
	}
	s.conn = nil
	s.client = nil

	return nil
}

// Update replaces the current connection with the given one, may be nil to
// indicate that a connection is currently unavailable.
func (s *GRPCService) Update(c *grpc.ClientConn) {
	s.l.Lock()
	defer s.l.Unlock()

	if s.conn != nil {
		s.conn.Close()
	}
	if c == nil {
		s.conn = nil
		s.client = nil
	} else {
		s.conn = c
		s.client = ggrpc.NewProcessorClient(c)
	}
}

func isTemporaryError(err error) bool {
	// Tell Fleetspeak to retry (minutes later) in the most obviously retryable
	// cases. Assume permission issues are configuration errors which will be
	// fixed eventually.
	s, ok := status.FromError(err)
	if !ok {
		return false
	}
	switch s.Code() {
	case codes.DeadlineExceeded,
		codes.Unavailable,
		codes.Aborted,
		codes.Canceled,
		codes.Unauthenticated,
		codes.PermissionDenied:
		return true
	default:
		return false
	}
}

func (s *GRPCService) ProcessMessage(ctx context.Context, m *fspb.Message) error {
	var err error
	d := time.Second

	s.l.RLock()
	defer s.l.RUnlock()
	if s.client == nil {
		return service.TemporaryError{E: errors.New("connection unavailable")}
	}

	// TODO: Remove retry logic when possible.
	for {
		_, err = s.client.Process(ctx, m)
		if err == nil {
			return nil
		}
		if !isTemporaryError(err) {
			return err
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return service.TemporaryError{E: err}
		case <-t.C:
			d = d * 2
		}
	}
}

// Factory is a server.ServiceFactory that creates a GRPCService.
//
// cfg must contain a fleetspeak.grpcservice.Config message describing
// how to dial the target grpc server.
func Factory(cfg *spb.ServiceConfig) (service.Service, error) {
	conf := &gpb.Config{}
	if err := cfg.Config.UnmarshalTo(conf); err != nil {
		return nil, err
	}

	switch {
	case conf.Insecure:
		con, err := grpc.DialContext(context.Background(), conf.Target, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return nil, err
		}
		return NewGRPCService(con), nil
	case conf.CertFile != "":
		cred, err := credentials.NewClientTLSFromFile(conf.CertFile, "")
		if err != nil {
			return nil, err
		}
		con, err := grpc.DialContext(context.Background(), conf.Target, grpc.WithTransportCredentials(cred))
		if err != nil {
			return nil, err
		}
		return NewGRPCService(con), nil
	default:
		return nil, fmt.Errorf("GRPCService requires either insecure or cert_file to be set, got: %+v", conf.String())
	}
}
