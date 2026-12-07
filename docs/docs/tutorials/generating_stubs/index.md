---
layout: default
title: Generating stubs
parent: Tutorials
nav_order: 2
has_children: true
---

For generating the stubs, we have three alternatives: `protoc`, `buf` and EasyP. `protoc` is the more classic generation experience that is used widely in the industry, but it has a pretty steep learning curve. `buf` is a newer tool that is built with user experience and speed in mind. It also offers linting and breaking change detection, something `protoc` doesn't offer. EasyP also offers linting and breaking change detection, and fetches dependencies such as `googleapis` directly from Git repositories. We offer instructions for all three here.
