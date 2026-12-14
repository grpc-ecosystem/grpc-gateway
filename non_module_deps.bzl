"""Module extension for non-module dependencies."""

load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

def _non_module_deps_impl(
        # buildifier: disable=unused-variable
        mctx):
    # TODO(bazelbuild/buildtools#1204): Remove when available as module.
    http_archive(
        name = "com_github_bazelbuild_buildtools",
        sha256 = "702c430e765721c7936e60904bbd61d66a1830940caefc03b8f0df08281a50f1",
        strip_prefix = "buildtools-10.3.0",
        urls = ["https://github.com/bazelbuild/buildtools/archive/v10.3.0.tar.gz"],
    )
    http_archive(
        name = "com_github_tailscale_hujson",
        build_file_content = """load("@io_bazel_rules_go//go:def.bzl", "go_library")

go_library(
    name = "hujson",
    srcs = glob(["*.go"], exclude = ["*_test.go"]),
    importpath = "github.com/tailscale/hujson",
    visibility = ["//visibility:public"],
)
""",
        sha256 = "c751d86413f6d06915eabd1b4c3b4683adf426d3dc785a4fe95f759c83291f67",
        strip_prefix = "hujson-8cf2fc3ee7af239c755a8097d632da5638cea27c",
        urls = ["https://github.com/tailscale/hujson/archive/8cf2fc3ee7af239c755a8097d632da5638cea27c.tar.gz"],
    )
    http_archive(
        name = "com_github_google_safeopen",
        patch_cmds = [
            "find . -name BUILD.bazel -type f -print0 | xargs -0 sed -i 's|@go_sys//|@org_golang_x_sys//|g'",
        ],
        sha256 = "0f10a4457d47fef681d60b88b2f771b0248ca37ee22b448ce6c46920faf9d1cd",
        strip_prefix = "safeopen-43626d6f468560fc611ad54f1f17f3a455dbe92d",
        urls = ["https://github.com/google/safeopen/archive/43626d6f468560fc611ad54f1f17f3a455dbe92d.zip"],
    )

non_module_deps = module_extension(
    implementation = _non_module_deps_impl,
)
