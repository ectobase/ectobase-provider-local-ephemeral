---
title: "Chart values"
description: "Every value of the provider's Helm chart, with its default"
---

# Chart values

The chart [`ectobase-provider-local-ephemeral`](https://github.com/ectobase/ectobase-provider-local-ephemeral/tree/main/deploy/helm/ectobase-provider-local-ephemeral)
installs the volumeprovider in central and the volumeplugin in a cell. Both are off by default: turn on the one that
belongs there. [Commands](commands.md) explains the flags.

This is its `values.yaml`:

```yaml
--8<-- "deploy/helm/ectobase-provider-local-ephemeral/values.yaml"
```
