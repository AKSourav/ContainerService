//go:build linux

package runtime

import "syscall"

const (
	syscallSIGTERM = syscall.SIGTERM
	syscallSIGKILL = syscall.SIGKILL
)

type kataOptions struct {
	ConfigPath string `protobuf:"bytes,1,opt,name=config_path,json=configPath,proto3" json:"config_path,omitempty"`
}

func (o *kataOptions) Reset()         { *o = kataOptions{} }
func (o *kataOptions) String() string { return o.ConfigPath }
func (*kataOptions) ProtoMessage()    {}
