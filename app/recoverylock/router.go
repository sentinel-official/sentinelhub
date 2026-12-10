package recoverylock

import (
	"context"
	"slices"

	gogogrpc "github.com/cosmos/gogoproto/grpc"
	"google.golang.org/grpc"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
)

type Configurator struct {
	module.Configurator

	Lock *Lock
}

func (c Configurator) MsgServer() gogogrpc.Server {
	return messageServer{Server: c.Configurator.MsgServer(), lock: c.Lock}
}

type messageServer struct {
	gogogrpc.Server

	lock *Lock
}

// RegisterService wraps the actual request passed by BaseApp. The SDK's
// registration probe supplies a nil server and must reach the original handler.
func (s messageServer) RegisterService(desc *grpc.ServiceDesc, service interface{}) {
	wrapped := *desc

	wrapped.Methods = slices.Clone(desc.Methods)
	for i, method := range wrapped.Methods {
		wrapped.Methods[i].Handler = func(server interface{}, ctx context.Context, decode func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
			if server == nil {
				return method.Handler(server, ctx, decode, interceptor)
			}

			return method.Handler(server, ctx, decode, func(callCtx context.Context, request interface{}, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (interface{}, error) {
				return interceptor(callCtx, request, info, func(actualCtx context.Context, actual interface{}) (interface{}, error) {
					sdkCtx := sdk.UnwrapSDKContext(actualCtx)
					if !s.lock.active(sdkCtx) {
						return next(actualCtx, actual)
					}

					msg := actual.(sdk.Msg)
					if protocolVPN(sdkCtx, msg) {
						return next(actualCtx, actual)
					}

					top, _ := sdkCtx.Value(directKey{}).([]sdk.Msg)
					if _, err := s.lock.check(sdkCtx, msg, slices.Contains(top, msg)); err != nil {
						return nil, err
					}

					if err := s.lock.checkGroup(actualCtx, msg); err != nil {
						return nil, err
					}

					if err := s.lock.checkContractSpend(sdkCtx, msg, true); err != nil {
						return nil, err
					}

					child := sdkCtx.WithValue(directKey{}, []sdk.Msg(nil))

					return next(context.WithValue(actualCtx, sdk.SdkContextKey, child), actual)
				})
			})
		}
	}

	s.Server.RegisterService(&wrapped, service)
}
