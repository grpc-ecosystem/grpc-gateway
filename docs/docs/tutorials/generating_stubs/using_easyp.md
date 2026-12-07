---
layout: default
title: Generating stubs using EasyP
nav_order: 2
parent: Generating stubs
grand_parent: Tutorials
---

# Generating stubs using EasyP

[EasyP](https://github.com/easyp-tech/easyp) is a protobuf CLI that provides linting, breaking change detection, dependency management and generation. Dependencies are fetched directly from Git repositories. Please find installation instructions on [https://easyp.tech/docs/introduction/install](https://easyp.tech/docs/introduction/install).

From the root of your repository, create the configuration for a module whose `.proto` files live in the `proto` directory:

```sh
$ easyp init --module github.com/myuser/myrepo --root proto
```

This creates three files: `protobuf.mod` describes the module and its dependencies, `easyp.yaml` configures linting and breaking change detection, and `easyp.gen.yaml` configures generation.

To generate type and gRPC stubs for Go, replace the contents of `easyp.gen.yaml` with:

```yaml
version: v1
plugins:
  - name: go
    out: proto
    opts:
      paths: source_relative
  - name: go-grpc
    out: proto
    opts:
      paths: source_relative
```

We use the `go` and `go-grpc` plugins to generate Go types and gRPC service definitions. EasyP runs the `protoc-gen-go` and `protoc-gen-go-grpc` binaries installed earlier from your `$PATH`. We're outputting the generated files relative to the `proto` folder, and we're using the `paths=source_relative` option, which means that the generated files will appear in the same directory as the source `.proto` file.

`protoc-gen-go` needs to know the Go import path of the generated package. If `hello_world.proto` doesn't set it yet, add this line after the `package` statement:

```protobuf
option go_package = "github.com/myuser/myrepo/proto/helloworld";
```

Then run

```sh
$ easyp generate
```

This will have generated a `*.pb.go` and a `*_grpc.pb.go` file for each protobuf package in our `proto` file hierarchy.

[Next](../creating_main.go.md){: .btn .btn-primary .fs-5 .mb-4 .mb-md-0 .mr-2 }
