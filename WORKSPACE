workspace(name = "grpc_ecosystem_grpc_gateway")

load("@bazel_tools//tools/build_defs/repo:git.bzl", "git_repository")
load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

http_archive(
    name = "bazel_features",
    sha256 = "6791dbf85c0a8edf5be06d74bdf5161470dc91a802f4734cbf84d7d335cb3d9e",
    strip_prefix = "bazel_features-1.57.0",
    url = "https://github.com/bazel-contrib/bazel_features/releases/download/v1.57.0/bazel_features-v1.57.0.tar.gz",
)

load("@bazel_features//:deps.bzl", "bazel_features_deps")

bazel_features_deps()

http_archive(
    name = "rules_python",
    sha256 = "44e988b012873b47c710f53bfcd561e023f90417eb2991da61cf9205e2f16f6a",
    strip_prefix = "rules_python-2.5.2",
    url = "https://github.com/bazelbuild/rules_python/releases/download/2.5.2/rules_python-2.5.2.tar.gz",
)

load("@rules_python//python:repositories.bzl", "py_repositories")

py_repositories()

http_archive(
    name = "com_google_googletest",
    sha256 = "63b9c77751a5b8f492486005f67533fdc58682b67476fcb91650be5958d5195a",
    strip_prefix = "googletest-1.18.0",
    urls = ["https://github.com/google/googletest/archive/v1.18.0.zip"],
)

# Define before rules_proto, otherwise we receive the version of com_google_protobuf from there
http_archive(
    name = "com_google_protobuf",
    sha256 = "4183b5142e70e8be782db7dcb63b97b6ae2e7583800d850c50d11d40ddf0f58f",
    strip_prefix = "protobuf-37.0",
    urls = ["https://github.com/protocolbuffers/protobuf/archive/v37.0.tar.gz"],
)

http_archive(
    name = "googleapis",
    sha256 = "7336b673c9c11cd04b08ffab748cd11a5dcacee06e6d0a78ecf492c72d0a9b4a",
    strip_prefix = "googleapis-240b58fe7058f6fff77cba02f51d600170b6c421",
    urls = [
        "https://github.com/googleapis/googleapis/archive/b958589b4265234f5052c120077ca729f9e372e7.zip",
    ],
)

load("@googleapis//:repository_rules.bzl", "switched_rules_by_language")

switched_rules_by_language(
    name = "com_google_googleapis_imports",
)

http_archive(
    name = "bazel_skylib",
    sha256 = "37cdfbc6faefea94f7b37760a305c98c08981116c2bc9e821e3b423221fad8c8",
    urls = [
        "https://mirror.bazel.build/github.com/bazelbuild/bazel-skylib/releases/download/1.9.2/bazel-skylib-1.9.2.tar.gz",
        "https://github.com/bazelbuild/bazel-skylib/releases/download/1.9.2/bazel-skylib-1.9.2.tar.gz",
    ],
)

load("@bazel_skylib//:workspace.bzl", "bazel_skylib_workspace")

bazel_skylib_workspace()

http_archive(
    name = "rules_proto",
    sha256 = "14a225870ab4e91869652cfd69ef2028277fc1dc4910d65d353b62d6e0ae21f4",
    strip_prefix = "rules_proto-7.1.0",
    urls = [
        "https://github.com/bazelbuild/rules_proto/archive/refs/tags/7.1.0.tar.gz",
    ],
)

load("@rules_proto//proto:repositories.bzl", "rules_proto_dependencies")

rules_proto_dependencies()

load("@rules_proto//proto:toolchains.bzl", "rules_proto_toolchains")

rules_proto_toolchains()

http_archive(
    name = "io_bazel_rules_go",
    sha256 = "d4a6e93dc63944172bc3b915a11bfa8d7391c9f1fdc11d7e43724f497617f0e5",
    urls = [
        "https://mirror.bazel.build/github.com/bazelbuild/rules_go/releases/download/v0.65.0/rules_go-v0.65.0.zip",
        "https://github.com/bazelbuild/rules_go/releases/download/v0.65.0/rules_go-v0.65.0.zip",
    ],
)

load("@io_bazel_rules_go//go:deps.bzl", "go_register_toolchains", "go_rules_dependencies")

go_rules_dependencies()

go_register_toolchains(version = "1.26.0")

http_archive(
    name = "bazel_gazelle",
    sha256 = "2f3768d1c257ee6802680397ffadd3d84bb7f0ee3a5944b9a810181ba76e52df",
    urls = [
        "https://mirror.bazel.build/github.com/bazelbuild/bazel-gazelle/releases/download/v0.55.0/bazel-gazelle-v0.55.0.tar.gz",
        "https://github.com/bazelbuild/bazel-gazelle/releases/download/v0.55.0/bazel-gazelle-v0.55.0.tar.gz",
    ],
)

load("@bazel_gazelle//:deps.bzl", "gazelle_dependencies")

# Use gazelle to declare Go dependencies in Bazel.
# gazelle:repository_macro repositories.bzl%go_repositories

load("//:repositories.bzl", "go_repositories")

go_repositories()

# This must be invoked after our explicit dependencies
# See https://github.com/bazelbuild/bazel-gazelle/issues/1115.
gazelle_dependencies()

load("@com_google_protobuf//:protobuf_deps.bzl", "protobuf_deps")

protobuf_deps()

http_archive(
    name = "rules_shell",
    sha256 = "12edf8c13d46c4408a860da4fd109b58e56f68cd1eb757746291f89e9ea6c17c",
    strip_prefix = "rules_shell-0.10.0",
    url = "https://github.com/bazelbuild/rules_shell/releases/download/v0.10.0/rules_shell-v0.10.0.tar.gz",
)

load("@rules_shell//shell:repositories.bzl", "rules_shell_dependencies", "rules_shell_toolchains")

rules_shell_dependencies()

rules_shell_toolchains()

http_archive(
    name = "com_github_bazelbuild_buildtools",
    sha256 = "702c430e765721c7936e60904bbd61d66a1830940caefc03b8f0df08281a50f1",
    strip_prefix = "buildtools-10.3.0",
    urls = ["https://github.com/bazelbuild/buildtools/archive/v10.3.0.tar.gz"],
)

load("@com_github_bazelbuild_buildtools//buildifier:deps.bzl", "buildifier_dependencies")

buildifier_dependencies()
