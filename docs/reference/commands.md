---
title: "Commands"
description: "The programs of the provider and their flags"
---

# Commands

The chart sets the flags from `volumeprovider.flags` and `volumeplugin.flags` ([Chart values](chart.md)), and those with
paths inside of its pods by itself. This is what each program prints with `--help`.

## ectobase-local-ephemeral-volumeprovider

It runs in central and serves one VolumePool.

```text
--8<-- "docs/reference/ectobase-local-ephemeral-volumeprovider.txt"
```

## ectobase-local-ephemeral-volumeplugin

It runs on each host and makes its disks.

```text
--8<-- "docs/reference/ectobase-local-ephemeral-volumeplugin.txt"
```
