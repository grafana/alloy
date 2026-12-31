---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.receiver.sdlc/
description: Learn about otelcol.receiver.sdlc
labels:
  stage: experimental
  products:
    - oss
title: otelcol.receiver.sdlc
---

# `otelcol.receiver.sdlc`

`otelcol.receiver.sdlc` emits Kubernetes Deployment, StatefulSet, and DaemonSet rollouts as `grafana.sdlc.change` events, encoded as OpenTelemetry logs.
It watches workloads across all namespaces and reports their creation and four rollout transitions: `rollout_started`, `rollout_succeeded`, `rollout_stalled`, and `rollout_superseded`.
It also reports the runtime images of each new rollout as `rollout_images_resolved`.
Replica-only scaling doesn't start a rollout or open image collection.
Shared Pod, ReplicaSet, and ControllerRevision watches collect runtime image identities for newly observed rollouts.
It also watches ConfigMaps and Secrets across all namespaces and reports their creation and updates.
Secret content is never read.

You can specify multiple `otelcol.receiver.sdlc` components by giving them different labels.

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Usage

```alloy
otelcol.receiver.sdlc "<LABEL>" {
  output {
    logs = <OTEL_LOG_CONSUMER_LIST>
  }
}
```

## Arguments

You can use the following arguments with `otelcol.receiver.sdlc`:

| Name           | Type     | Description                                      | Default | Required |
| -------------- | -------- | ------------------------------------------------ | ------- | -------- |
| `cluster_name` | `string` | Human-readable name of the Kubernetes cluster. Used as the provider ID. | `""`    | no       |
| `cluster_uid`  | `string` | Stable identifier for the Kubernetes cluster.    | `""`    | no       |

When `cluster_uid` is empty, the component uses the UID of the `kube-system` Namespace as the cluster UID.
When `cluster_name` is empty, the component uses the cluster UID as the provider ID.
Set `cluster_name` for a readable provider ID.
Adding it later changes the provider ID of subsequent events.

## Blocks

You can use the following blocks with `otelcol.receiver.sdlc`:

{{< docs/alloy-config >}}

| Block                                       | Description                                                  | Required |
| ------------------------------------------- | ------------------------------------------------------------ | -------- |
| [`client`][client]                          | Configures the Kubernetes client.                                      | no       |
| `client` > [`authorization`][authorization] | Configures generic authorization for Kubernetes API requests.          | no       |
| `client` > [`basic_auth`][basic_auth]       | Configures basic authentication for Kubernetes API requests.           | no       |
| `client` > [`oauth2`][oauth2]               | Configures OAuth 2.0 authentication for Kubernetes API requests.       | no       |
| `client` > [`tls_config`][tls_config]       | Configures TLS for connections to the Kubernetes API server.           | no       |
| [`clustering`][clustering]                  | Configures cluster-wide ownership of the Kubernetes watcher.           | no       |
| [`configmaps`][configmaps]                  | Configures ConfigMap change tracking.                                  | no       |
| [`daemonsets`][daemonsets]                  | Configures DaemonSet rollout tracking.                                 | no       |
| [`exclude`][exclude]                        | Configures objects to ignore.                                          | no       |
| `exclude` > [`annotation`][exclude_annotation] | Matches annotations of objects to ignore.                           | no       |
| `exclude` > [`field`][exclude_field]        | Matches metadata fields of objects to ignore.                          | no       |
| `exclude` > [`label`][exclude_label]        | Matches labels of objects to ignore.                                   | no       |
| [`extract`][extract]                        | Configures metadata, labels, and annotations to attach to events.      | no       |
| `extract` > [`annotation`][annotation]      | Selects annotations to attach to events.                               | no       |
| `extract` > [`field`][field]                | Selects metadata fields to attach to events.                           | no       |
| `extract` > [`label`][label]                | Selects labels to attach to events.                                    | no       |
| [`output`][output]                          | Configures where to send workload events.                               | yes      |
| [`secrets`][secrets]                        | Configures Secret change tracking.                                     | no       |
| [`statefulsets`][statefulsets]              | Configures StatefulSet rollout tracking.                               | no       |

[annotation]: #annotation
[authorization]: #authorization
[basic_auth]: #basic_auth
[client]: #client
[clustering]: #clustering
[configmaps]: #configmaps
[daemonsets]: #daemonsets
[exclude]: #exclude
[exclude_annotation]: #annotation-exclude
[exclude_field]: #field-exclude
[exclude_label]: #label-exclude
[extract]: #extract
[field]: #field
[label]: #label
[oauth2]: #oauth2
[output]: #output
[secrets]: #secrets
[statefulsets]: #statefulsets
[tls_config]: #tls_config

{{< /docs/alloy-config >}}

### `client`

The `client` block configures the Kubernetes client.
If the `client` block isn't provided, the component uses in-cluster configuration and the service account of the {{< param "PRODUCT_NAME" >}} Pod.
The `authorization`, `basic_auth`, `oauth2`, and `tls_config` blocks described in the following sections must be nested inside `client`.
They configure requests to the Kubernetes API server and don't configure the component's `output` destination.

The following arguments are supported:

| Name                     | Type                | Description                                                                                      | Default | Required |
| ------------------------ | ------------------- | ------------------------------------------------------------------------------------------------ | ------- | -------- |
| `api_server`             | `string`            | URL of the Kubernetes API server.                                                                |         | no       |
| `bearer_token_file`      | `string`            | File containing a bearer token to authenticate with.                                             |         | no       |
| `bearer_token`           | `secret`            | Bearer token to authenticate with.                                                               |         | no       |
| `enable_http2`           | `bool`              | Whether HTTP2 is supported for requests.                                                         | `true`  | no       |
| `follow_redirects`       | `bool`              | Whether redirects returned by the server should be followed.                                     | `true`  | no       |
| `http_headers`           | `map(list(secret))` | Custom HTTP headers to send with each request.                                                    |         | no       |
| `kubeconfig_file`        | `string`            | Path of the `kubeconfig` file to use for connecting to Kubernetes.                               |         | no       |
| `no_proxy`               | `string`            | Comma-separated list of IP addresses, CIDR notations, and domain names to exclude from proxying. |         | no       |
| `proxy_connect_header`   | `map(list(secret))` | Headers to send to proxies during CONNECT requests.                                              |         | no       |
| `proxy_from_environment` | `bool`              | Use the proxy URL indicated by environment variables.                                            | `false` | no       |
| `proxy_url`              | `string`            | HTTP proxy to send requests through.                                                             |         | no       |

At most one of the following can be provided:

* [`authorization`](#authorization) block
* [`basic_auth`](#basic_auth) block
* [`bearer_token_file`](#client) argument
* [`bearer_token`](#client) argument
* [`oauth2`](#oauth2) block

{{< docs/shared lookup="reference/components/http-client-proxy-config-description.md" source="alloy" version="<ALLOY_VERSION>" >}}

#### `authorization`

{{< docs/shared lookup="reference/components/authorization-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

#### `basic_auth`

{{< docs/shared lookup="reference/components/basic-auth-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

#### `oauth2`

{{< docs/shared lookup="reference/components/oauth2-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

#### `tls_config`

{{< docs/shared lookup="reference/components/tls-config-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `clustering`

The `clustering` block assigns collection to one {{< param "PRODUCT_NAME" >}} cluster member:

| Name      | Type   | Description                                               | Default | Required |
| --------- | ------ | --------------------------------------------------------- | ------- | -------- |
| `enabled` | `bool` | Assign the watcher to one {{< param "PRODUCT_NAME" >}} cluster member. | `false` | yes      |

When clustering is enabled, consistent hashing assigns the component to one {{< param "PRODUCT_NAME" >}} cluster member.
Ownership moves to another member when the owner stops or the cluster membership changes.
The replacement member establishes a fresh baseline from the Kubernetes API without replaying existing rollouts.
Before starting the watcher, a new owner waits for 30 seconds without a cluster membership notification, up to a maximum of 90 seconds.
This delay reduces watcher restarts while members join, but doesn't guarantee exclusive ownership during a network partition.

If {{< param "PRODUCT_NAME" >}} isn't running in clustered mode, the block has no effect and every configured instance watches the Kubernetes cluster.

### `configmaps`

The `configmaps` block configures ConfigMap change tracking:

| Name      | Type     | Description                                               | Default  | Required |
| --------- | -------- | --------------------------------------------------------- | -------- | -------- |
| `content` | `string` | How much of the `data` and `binaryData` fields to report. | `"keys"` | no       |
| `enabled` | `bool`   | Track ConfigMaps in all namespaces.                       | `true`   | no       |

`content` accepts the following values:

* `all`: Report the keys with their values in the snapshots.
* `keys`: Report the keys with redacted placeholders as values in the snapshots. The placeholders show which values changed.
* `metadata`: Don't report `data` or `binaryData`. The component reads ConfigMaps through the metadata API, so their content never reaches {{< param "PRODUCT_NAME" >}}.

ConfigMaps can contain credentials.
Use `all` only when every ConfigMap in the cluster can be exported to the `output` destination.
With `all`, {{< param "PRODUCT_NAME" >}} keeps the content of every ConfigMap in memory.

### `daemonsets`

The `daemonsets` block configures DaemonSet rollout tracking:

| Name      | Type   | Description                                 | Default | Required |
| --------- | ------ | ------------------------------------------- | ------- | -------- |
| `enabled` | `bool` | Track DaemonSet rollouts in all namespaces. | `true`  | no       |

DaemonSet revisions are stored as ControllerRevisions, so the component also watches ControllerRevisions while DaemonSet tracking is enabled.

### `exclude`

The `exclude` block ignores Deployments, StatefulSets, DaemonSets, ConfigMaps, and Secrets that match all of its rules.
The component doesn't report any events for an excluded object, including its creation, rollouts, and resolved images.
You can specify this block multiple times.
The component ignores an object that matches any `exclude` block.

The `exclude` block doesn't support any arguments and is configured fully through the [`annotation`][exclude_annotation], [`field`][exclude_field], and [`label`][exclude_label] blocks.
Each `exclude` block requires at least one of these blocks.
Rules match the metadata of the changed object, not its Pod template.

The component evaluates rules each time it observes an object, so a label or annotation change can move an object in or out of scope:

* When an object becomes excluded, the component drops it without reporting events, including for a rollout in progress.
* When an object is no longer excluded, the component uses its current state as a baseline, like for objects that exist when the component starts, and reports its next change.

The component still lists and watches excluded objects, so exclusions don't change the required [Kubernetes permissions](#kubernetes-permissions).

The following example ignores every object in the `kube-system` Namespace, and Helm release Secrets in all namespaces:

```alloy
exclude {
  field {
    key   = "metadata.namespace"
    value = "kube-system"
  }
}

exclude {
  field {
    key   = "kind"
    value = "Secret"
  }
  label {
    key   = "owner"
    value = "helm"
  }
}
```

#### `annotation` exclude

The `annotation` block matches an annotation of the changed object.
You can specify this block multiple times.

| Name    | Type     | Description                            | Default    | Required |
| ------- | -------- | -------------------------------------- | ---------- | -------- |
| `key`   | `string` | Annotation key to match.               |            | yes      |
| `op`    | `string` | Operation to apply to the annotation.  | `"equals"` | no       |
| `value` | `string` | Annotation value to compare.           |            | no       |

`op` accepts the following values:

* `equals`: The annotation must have the value `value`.
* `not-equals`: The annotation must be missing or have a value other than `value`.
* `exists`: The annotation must be present.
* `does-not-exist`: The annotation must be missing.

`value` is required with `equals` and `not-equals`, and you can't set it with `exists` or `does-not-exist`.
The `kubectl.kubernetes.io/last-applied-configuration` annotation supports only `exists` and `does-not-exist`.

For ConfigMaps and Secrets, {{< param "PRODUCT_NAME" >}} keeps only hashes of the values of [ignored annotations](#change-details) in memory, unless `equals` and `not-equals` rules compare them.

#### `field` exclude

The `field` block matches a metadata field of the changed object.
You can specify this block multiple times.

| Name    | Type     | Description                       | Default    | Required |
| ------- | -------- | --------------------------------- | ---------- | -------- |
| `key`   | `string` | Field to match.                   |            | yes      |
| `op`    | `string` | Operation to apply to the field.  | `"equals"` | no       |
| `value` | `string` | Field value to compare.           |            | yes      |

`key` accepts the following values:

* `kind`: The kind of the object. `value` must be `Deployment`, `StatefulSet`, `DaemonSet`, `ConfigMap`, or `Secret`.
* `metadata.name`: The name of the object.
* `metadata.namespace`: The namespace of the object.

`op` accepts the following values:

* `equals`: The field must have the value `value`.
* `not-equals`: The field must have a value other than `value`.

The following example ignores every object outside the `production` Namespace:

```alloy
exclude {
  field {
    key   = "metadata.namespace"
    value = "production"
    op    = "not-equals"
  }
}
```

#### `label` exclude

The `label` block matches a label of the changed object.
You can specify this block multiple times.

| Name    | Type     | Description                       | Default    | Required |
| ------- | -------- | --------------------------------- | ---------- | -------- |
| `key`   | `string` | Label key to match.               |            | yes      |
| `op`    | `string` | Operation to apply to the label.  | `"equals"` | no       |
| `value` | `string` | Label value to compare.           |            | yes      |

`op` accepts the following values:

* `equals`: The label must have the value `value`.
* `not-equals`: The label must be missing or have a value other than `value`.

### `extract`

The `extract` block selects metadata fields, labels, and annotations of the changed object to attach to its events in the `labels` map attribute.
The changed object is the Deployment, StatefulSet, DaemonSet, ConfigMap, or Secret that the event describes.
By default, the component attaches no metadata fields, labels, or annotations.

You can use the following argument with the `extract` block:

| Name         | Type           | Description                                                     | Default | Required |
| ------------ | -------------- | --------------------------------------------------------------- | ------- | -------- |
| `statements` | `list(string)` | [OTTL][] statements that set, format, or remove map keys.       | `[]`    | no       |

Metadata fields, labels, annotations, and statement results share one map.
The component applies `field` rules, then `label` rules, then `annotation` rules, and a later rule overwrites a key that an earlier rule set.
`statements` run last, in order.
Values longer than 2048 bytes are truncated.
The component never attaches the `kubectl.kubernetes.io/last-applied-configuration` annotation, which contains the full applied manifest, including Secret data.

{{< admonition type="caution" >}}
Annotation rules also apply to Secrets.
A broad `key_regex`, such as `.*`, can export annotation values that tools or users store on Secrets.
{{< /admonition >}}

#### `annotation`

The `annotation` block selects annotations to attach to events.
You can specify this block multiple times.

| Name        | Type     | Description                                                     | Default | Required |
| ----------- | -------- | --------------------------------------------------------------- | ------- | -------- |
| `key`       | `string` | Annotation key to attach.                                       |         | no       |
| `key_regex` | `string` | Regular expression that matches the annotation keys to attach.  |         | no       |
| `tag_name`  | `string` | Map key to use instead of the annotation key.                   |         | no       |

The `annotation` block accepts the same arguments as the [`label`][label] block and follows the same rules.

#### `field`

The `field` block selects a metadata field of the changed object to attach to events.
You can specify this block multiple times.

| Name       | Type     | Description                               | Default | Required |
| ---------- | -------- | ----------------------------------------- | ------- | -------- |
| `key`      | `string` | Metadata field to attach.                 |         | yes      |
| `tag_name` | `string` | Map key to use instead of the field name. |         | no       |

`key` must be `name` or `namespace`.
When you omit `tag_name`, the map key is the field name.
Fields with empty values are skipped.

Because `field` rules apply first, a `label` or `annotation` rule with the same map key overrides the field.
The following example sets `service` to the `app.kubernetes.io/name` label, or to the object name when the object doesn't have that label:

```alloy
extract {
  field {
    key      = "name"
    tag_name = "service"
  }
  label {
    key      = "app.kubernetes.io/name"
    tag_name = "service"
  }
}
```

#### `label`

The `label` block selects labels to attach to events.
You can specify this block multiple times.

| Name        | Type     | Description                                                | Default | Required |
| ----------- | -------- | ---------------------------------------------------------- | ------- | -------- |
| `key`       | `string` | Label key to attach.                                       |         | no       |
| `key_regex` | `string` | Regular expression that matches the label keys to attach.  |         | no       |
| `tag_name`  | `string` | Map key to use instead of the label key.                   |         | no       |

Set exactly one of `key` or `key_regex`.
The `key_regex` expression must match the whole key.
With `key_regex`, keys with empty values are skipped, and `tag_name` must reference a capture group, such as `$1` or `${name}`.
When you omit `tag_name`, the map key is the original key.
Extracted values are confined to the `labels` map, so they can't overwrite other event attributes.

The following example attaches the `team` label, every `app.kubernetes.io/` label, and the change cause:

```alloy
extract {
  label {
    key = "team"
  }
  label {
    key_regex = "app\\.kubernetes\\.io/(.*)"
    tag_name  = "app.$1"
  }
  annotation {
    key      = "kubernetes.io/change-cause"
    tag_name = "change_cause"
  }
}
```

A Deployment labeled `app.kubernetes.io/name: checkout` produces the `app.name` key with the value `checkout` in the `grafana.sdlc.labels` attribute.

#### Statements

Statements use the same syntax and [OTTL functions][] as [`otelcol.processor.transform`][otelcol.processor.transform] in the `log` context, but they only change the `labels` map.
Each statement can read and write the following paths:

- `log.attributes`: The map built by the `field`, `label`, and `annotation` rules. The component attaches only this map to the event.
- `resource.attributes`: A read-only view of the changed object, with the `name` and `namespace` metadata fields and a `labels` map of its labels. Changes to this path are discarded.

Statements can't read the object's annotations.
To use an annotation in a statement, select it with an [`annotation`][annotation] rule and read it from `log.attributes`.

The component converts values that aren't strings, such as numbers and booleans, to strings.
If a statement fails, the component logs a warning, skips the statement, and runs the remaining statements.

The following example sets a static `env` key, sets `service` to the namespace and name of the object, falls back to a default `team`, and removes the `name` key that the statements no longer need:

```alloy
extract {
  field {
    key = "name"
  }
  label {
    key = "team"
  }
  statements = [
    `set(log.attributes["env"], "production")`,
    `set(log.attributes["service"], Concat([resource.attributes["namespace"], log.attributes["name"]], "/"))`,
    `set(log.attributes["team"], "platform") where log.attributes["team"] == nil`,
    `delete_key(log.attributes, "name")`,
  ]
}
```

A Deployment named `checkout` in the `shop` namespace without a `team` label produces the keys `env: production`, `service: shop/checkout`, and `team: platform`.

[OTTL]: https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/{{< param "OTEL_VERSION" >}}/pkg/ottl/README.md
[OTTL functions]: https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/{{< param "OTEL_VERSION" >}}/pkg/ottl/ottlfuncs/README.md
[otelcol.processor.transform]: ../otelcol.processor.transform/

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block-logs.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `secrets`

The `secrets` block configures Secret change tracking:

| Name      | Type   | Description                      | Default | Required |
| --------- | ------ | -------------------------------- | ------- | -------- |
| `enabled` | `bool` | Track Secrets in all namespaces. | `true`  | no       |

The component reads Secrets through the metadata API, so Secret content never reaches {{< param "PRODUCT_NAME" >}}.
The API server still requires `list` and `watch` permissions on Secrets.
Secret snapshots contain label and annotation values, except for [ignored annotations](#change-details).

### `statefulsets`

The `statefulsets` block configures StatefulSet rollout tracking:

| Name      | Type   | Description                                   | Default | Required |
| --------- | ------ | --------------------------------------------- | ------- | -------- |
| `enabled` | `bool` | Track StatefulSet rollouts in all namespaces. | `true`  | no       |

StatefulSet revisions are stored as ControllerRevisions, so the component also watches ControllerRevisions while StatefulSet tracking is enabled.

## Kubernetes permissions

The component lists and watches Deployments, ReplicaSets, StatefulSets, DaemonSets, ControllerRevisions, Pods, ConfigMaps, and Secrets across all namespaces.
If `cluster_uid` is empty, it also reads the `kube-system` Namespace once to discover the cluster UID.
Grant its service account the following permissions:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: alloy-sdlc
rules:
  - apiGroups: ["apps"]
    resources: ["deployments", "replicasets", "statefulsets", "daemonsets", "controllerrevisions"]
    verbs: ["list", "watch"]
  - apiGroups: [""]
    resources: ["pods", "configmaps", "secrets"]
    verbs: ["list", "watch"]
  - apiGroups: [""]
    resources: ["namespaces"]
    resourceNames: ["kube-system"]
    verbs: ["get"]
```

You can omit the Namespace permission when you configure `cluster_uid`.
You can omit the ConfigMap or Secret permission when you disable the `configmaps` or `secrets` block.
You can omit the StatefulSet or DaemonSet permission when you disable the `statefulsets` or `daemonsets` block.
You can omit the ControllerRevision permission when you disable both blocks.
Without a required permission, the watcher doesn't become ready and emits no events.

## Event schema

Each event is one `grafana.sdlc.change` OTLP log record, version `1` of the SDLC change contract.
The log record has no body.
All attributes use the `grafana.sdlc.` prefix, which the following tables omit.

The component doesn't set a stack ID.
Send events to an ingest endpoint that is specific to your Grafana Cloud stack.

### Resource attributes

| Attribute | Value |
| --- | --- |
| `provider.type` | `k8s`. |
| `provider.id` | The `cluster_name`, or the cluster UID when `cluster_name` isn't set. |
| `provider.resource.type` | `deployment`, `statefulset`, `daemonset`, `configmap`, or `secret`. |
| `provider.resource.id` | `<namespace>/<name>` of the object. |
| `provider.resource.change.type` | The kind of change, described in the following sections. |

### Log record fields and attributes

| Field or attribute | Value |
| --- | --- |
| `eventName` | `grafana.sdlc.change`. |
| `timeUnixNano` | The event end time: the watcher's observation time, not an exact Kubernetes transition time. |
| `observedTimeUnixNano` | The same observation time. |
| `traceId` | For rollouts, derived from the rollout ID, so all events of one rollout share one trace. Not set for workload `created` events, ConfigMaps, and Secrets. `spanId` isn't set. |
| `schema.version` | `"1"`. |
| `provider.version` | The {{< param "PRODUCT_NAME" >}} version. |
| `event.id` | A deterministic hash that identifies the event. Retries preserve it. |
| `status` | Always `UNSET`. The kind of change is in `provider.resource.change.type`. |
| `start_time_unix_nano` | The event start time. |
| `type` | `intent` for `rollout_started`. `effect` for every other event. |
| `change.summary` | A human-readable description of the change. It doesn't include the resource name. |
| `change.version.before` | The previous workload revision, or the previous ConfigMap or Secret resource version. Omitted when unknown. |
| `change.version.after` | The workload revision of this rollout, the workload generation for a workload `created` event, or the ConfigMap or Secret resource version. |
| `change.context` | Ordered tables in `tables`, each with an `id`, `title`, `columns`, and `rows`. Omitted when it has no entries. |
| `change.diff` | A named JSON comparison in `documents` with [snapshots](#snapshots). Omitted when it has no entries. |
| `labels` | A map of metadata fields, labels, and annotations of the object, and values set by statements, configured by the [`extract`][extract] block. Omitted when it has no entries. |

The component doesn't set `service.ids`, `environment.id`, `owners`, `actor`, `tracing.enabled`, `logging.enabled`, `change.url`, or `change.git.*`.
Because `tracing.enabled` isn't set, the backend emits a span for each event.
Each rollout event is a span in the rollout's trace.

### Workload creation events

When the watcher observes a Deployment, StatefulSet, or DaemonSet that didn't exist in its baseline, it emits an event with `provider.resource.change.type` set to `created` and `change.summary` set to `Created`.
The event is a point in time.
The `containers` context table lists the requested containers. The [snapshot](#snapshots) after creation contains the workload.
Its first rollout is reported separately by a `rollout_started` event.
The `event.id` is a deterministic hash of the cluster UID, workload UID, and event type.

### Rollout events

The component emits the following lifecycle events:

| `provider.resource.change.type` | `change.summary` | Meaning |
| --- | --- | --- |
| `rollout_started` | `Rollout started` | The watcher observes a new controller-assigned revision after the controller observes the current generation. |
| `rollout_succeeded` | `Rollout succeeded` | The rollout has completed, as described in the following list. |
| `rollout_stalled` | `Rollout stalled: ProgressDeadlineExceeded` | Deployments only. The controller reports `Progressing=False` with reason `ProgressDeadlineExceeded`. |
| `rollout_superseded` | `Rollout superseded by revision <N>` | A newer revision replaces an unfinished rollout. |

A rollout succeeds under the following conditions:

* Deployment: the controller reports `NewReplicaSetAvailable`, all desired replicas are updated and available, and no old replicas remain in the replica count.
* StatefulSet: all desired replicas are available, and every Pod the update strategy replaces runs the update revision.
  With a `RollingUpdate` strategy and no partition, the controller must also promote the update revision to the current revision.
  With a partition, only ordinals at or above the partition are updated, so the rollout succeeds once those Pods run the update revision.
  With an `OnDelete` strategy, Pods change only when they're deleted, so the rollout can stay open for a long time.
* DaemonSet: every node that should run the DaemonSet runs an updated, available Pod.
  A DaemonSet scheduled on no nodes succeeds immediately.
  With an `OnDelete` strategy, the rollout can stay open for a long time, as for StatefulSets.

StatefulSets and DaemonSets have no progress deadline, so their rollouts never stall.
They remain open until they succeed or are superseded.

Each rollout event records the instant the watcher observed that change.
The `start_time_unix_nano` attribute equals `timeUnixNano`.
To measure rollout duration, compare the timestamps of `rollout_started` and the outcome event for the same `rollout_id`.
A rollout already in progress when the watcher starts can have an outcome without a start event.

Every rollout event has a single-row `rollout` table in `change.context.tables` with `revision`, `rollout_id`, and `namespace`.
When configured, it also contains `cluster_name`.
Rows in the `containers` table contain `name`, `init`, and the configured `image` from that rollout's template.
Runtime image identities are reported separately by the image collection event.
A `rollout_superseded` event also contains `superseded_by`, the replacement rollout ID.
StatefulSet and DaemonSet events also contain `update_strategy`.
StatefulSet events also contain `partition`, the lowest ordinal that receives the update.

The revision of a Deployment is its `deployment.kubernetes.io/revision` annotation.
The revision of a StatefulSet is the `revision` number of the ControllerRevision named by its update revision.
The revision of a DaemonSet is the highest `revision` number among its ControllerRevisions.
`rollout_id` is a deterministic hash of the cluster UID, workload UID, and controller-assigned revision.
Consumers can deduplicate using the event ID.
A rollback receives a new revision and therefore a new rollout ID, even when it reuses an older template.

A stalled rollout can subsequently succeed or be superseded.
Each event is emitted at most once per tracked rollout.
Success closes the rollout; later replica scaling or availability changes don't reopen it.
Paused Deployments and generations the controller hasn't observed don't emit transitions.
A template change while paused starts a rollout only after the controller applies it on resume.

### Change details

The `rollout_started` event compares [snapshots](#snapshots) in `change.diff.documents`.
The baseline is the previously observed rollout template; templates aren't reconstructed from historical ReplicaSets.
The optional `resource_changes` context table summarizes CPU and memory request and limit changes for matching containers.
A missing request or limit has no numeric delta.

Every field of the pod template keeps its value in snapshots, including container `command` and `args`, environment variable values, probes, lifecycle hooks, and volume options.

{{< admonition type="caution" >}}
Values set directly in the pod template, such as an environment variable `value`, are exported as they are.
Store credentials in Secrets and reference them with `valueFrom` or volumes, so that snapshots contain only the reference.
{{< /admonition >}}

The following annotations are left out of snapshots, because tools set them and they repeat other data or change without a configuration change:

* `kubectl.kubernetes.io/last-applied-configuration`, which contains the full manifest, including Secret data.
* `control-plane.alpha.kubernetes.io/leader`, which leader election updates continuously.
* `deployment.kubernetes.io/revision` and `deprecated.daemonset.template.generation`, which repeat the revision or generation.

For example, an image update and a CPU request increase produce this `change.diff`:

```json
{
  "documents": [
    {
      "name": "shop/api",
      "format": "json",
      "before": {
        "state": "present",
        "value": {
          "apiVersion": "apps/v1",
          "kind": "Deployment",
          "metadata": {
            "name": "api",
            "namespace": "shop",
            "uid": "<uid>"
          },
          "spec": {
            "template": {
              "spec": {
                "containers": [
                  {
                    "name": "api",
                    "image": "api:v1",
                    "resources": {
                      "requests": {
                        "cpu": "250m"
                      }
                    }
                  }
                ]
              }
            }
          }
        }
      },
      "after": {
        "state": "present",
        "value": {
          "apiVersion": "apps/v1",
          "kind": "Deployment",
          "metadata": {
            "name": "api",
            "namespace": "shop",
            "uid": "<uid>"
          },
          "spec": {
            "template": {
              "spec": {
                "containers": [
                  {
                    "name": "api",
                    "image": "api:v2",
                    "resources": {
                      "requests": {
                        "cpu": "500m"
                      }
                    }
                  }
                ]
              }
            }
          }
        }
      }
    }
  ]
}
```

### Snapshots

Events that describe a change of an object include snapshots of the object in `change.diff`:

| Event | Before state | After state |
| --- | --- | --- |
| Workload, ConfigMap, or Secret `created` | `absent` | `present` |
| `rollout_started` | `present` if known, otherwise `unknown` | `present` |
| ConfigMap or Secret `updated` | `present` | `present` |

Every snapshot contains `apiVersion` and `kind`.
A workload snapshot contains the workload's `metadata`, such as `name`, `namespace`, `uid`, `creationTimestamp`, `labels`, and `annotations`, and its pod template as `spec.template`.
The workload metadata is recorded when the watcher observes each revision.
Other workload `spec` fields, such as `replicas`, and `status` aren't included.
ConfigMap and Secret snapshots contain the object's `metadata`, including `name`, `namespace`, `uid`, `resourceVersion`, and `creationTimestamp`.
An update emits an event when its snapshots differ in more than `resourceVersion`.
The exception is objects whose content isn't read, as described in [ConfigMap and Secret events](#configmap-and-secret-events).

ConfigMap data in `keys` mode is replaced with placeholders such as `"[redacted:1a2b3c4d]"`.
The placeholder contains a short keyed hash of the value.
Within one event, equal values have the same placeholder and different values have different placeholders, so comparing `before` and `after` shows which values changed.
The key is random for each {{< param "PRODUCT_NAME" >}} process, so placeholders can't be checked against guessed values and don't match across restarts or between events from different processes.
Delivery retries resend the same record, so a retried event keeps its placeholders.
Ignored annotations, `metadata.managedFields`, and empty values are left out.

A snapshot is omitted when the object has no fields to include.
When an event with its snapshots would exceed 2 MiB, the component marks each available side as `omitted` with reason `size`.
An event that still exceeds 2 MiB, for example because of many large extracted labels, is dropped and logged.

### ConfigMap and Secret events

ConfigMap and Secret events are points in time with the following values:

| `provider.resource.change.type` | `change.summary` | Meaning |
| --- | --- | --- |
| `created` | `Created` | The watcher observes an object that didn't exist in its baseline. |
| `updated` | `Updated` | A compared field of the object changes. |

Deleting a ConfigMap or Secret doesn't emit an event.
Updates of an object that's being deleted, such as the removal of its finalizers, don't emit events either.
The `event.id` is a deterministic hash of the cluster UID, object UID, resource version, and event type.

`change.diff` contains the object [snapshots](#snapshots). These events have no `change.context`.
A `created` event is reported even for an object with no compared fields, such as a Secret without labels or annotations.

Metadata fields are compared and keep their values, such as `metadata.labels`, `metadata.annotations`, `metadata.ownerReferences`, and `metadata.finalizers`, and so does `immutable`.
The annotations that rollouts ignore are ignored here too.
`metadata.resourceVersion` isn't compared, and bookkeeping fields such as `metadata.managedFields` and `metadata.deletionTimestamp` are left out.

`data` and `binaryData` depend on the [`configmaps`][configmaps] `content`:

* `all`: Compared, and snapshots keep their values. `binaryData` values are base64-encoded.
* `keys`: Compared, and snapshots list the keys with [redacted placeholders](#snapshots) as values.
* `metadata`: Not read. Snapshots contain only metadata.

Secret data is never read, so Secret snapshots contain only metadata.

For example, a label change and a data change with `content` set to `keys` produce this `change.diff`:

```json
{
  "documents": [
    {
      "name": "shop/app",
      "format": "json",
      "before": {
        "state": "present",
        "value": {
          "apiVersion": "v1",
          "kind": "ConfigMap",
          "metadata": {
            "name": "app",
            "namespace": "shop",
            "uid": "<uid>",
            "resourceVersion": "41",
            "labels": {
              "team": "payments"
            }
          },
          "data": {
            "LOG_LEVEL": "[redacted:5e0f12aa]"
          }
        }
      },
      "after": {
        "state": "present",
        "value": {
          "apiVersion": "v1",
          "kind": "ConfigMap",
          "metadata": {
            "name": "app",
            "namespace": "shop",
            "uid": "<uid>",
            "resourceVersion": "42",
            "labels": {
              "team": "checkout"
            }
          },
          "data": {
            "LOG_LEVEL": "[redacted:c41b7d03]"
          }
        }
      }
    }
  ]
}
```

The metadata API doesn't return content.
For Secrets, and for ConfigMaps with `content` set to `metadata`, a new resource version without a metadata change is assumed to be a content change and is reported as `updated`, with snapshots that differ only in `resourceVersion`.
This includes a client-side `kubectl apply` of new content, which also changes the ignored `kubectl.kubernetes.io/last-applied-configuration` annotation.
A new resource version with a change of the `control-plane.alpha.kubernetes.io/leader` annotation comes from leader election and isn't reported.
This change is inferred: an update that only changes managed fields is also reported this way.

### Resolved container images

The component emits one image event when image collection closes for a newly observed rollout.
Its `provider.resource.change.type` is `rollout_images_resolved`.
Its `change.summary` is `Resolved runtime images: <container>=<image ID>, ...`, or `Partially resolved runtime images: ...` when `complete` is false.
Init containers are prefixed with `init:`.
The summary is limited to 1024 bytes; `change.context` has the complete list.

Collection opens when a new revision is observed, remains open while stalled, and
closes on success or supersession. Initial discovery and later replica scaling
don't open collection.

Deployment Pods are associated through their controller ReplicaSet and its Deployment owner
and revision. StatefulSet and DaemonSet Pods are associated through their workload owner and
their `controller-revision-hash` label. The receiver collects distinct runtime image IDs for each regular
and init container. At closure, bounded API reads collect available identities
that may not yet have reached the watches. Lifecycle events don't wait for these
reads. Pods created after the closing observation are excluded.

The `rollout` row includes `complete`. The `resolved_containers` table lists runtime images.
Each resolved container has `name`, `init`, `image` (the requested image),
and `runtime_image_ids` (a sorted array of distinct Kubernetes image IDs).
`complete` is false on supersession, failed final reads, missing identities,
insufficient observed Pods, or a zero-replica rollout. The field describes the
closing observation, not a guarantee that every future replica uses those images.

Runtime image IDs are preserved as reported by Kubernetes. They aren't guaranteed
to identify the same manifest or index as a build's provenance digest.
The event ID is deterministic for the rollout; delivery retries preserve its content.
Later scaling doesn't reopen collection or emit another image event.

### Delivery behavior

The initial watch listing establishes an in-memory baseline without emitting events.
An in-progress rollout found during startup can subsequently emit an outcome without a preceding `rollout_started` event.
Restarts and ownership changes don't replay missed events, and intermediate revisions can be missed between observations.
Objects created while the watcher is stopped become part of the baseline and don't emit a `created` event.
Deleting a workload emits no event and discards its tracked rollout and image collection state.
ConfigMap and Secret changes made while the watcher is stopped aren't reported, and consecutive updates between observations are reported as one change.
The component doesn't persist state or reconcile historical rollouts.

Downstream delivery failures are logged and retried with the original event ID and timestamp.
The queue is in memory and is lost on restart.
Retries can arrive out of order, so consumers must use rollout IDs instead of assuming arrival order.
The component doesn't emit reporting-error events or heartbeats.

## Exported fields

`otelcol.receiver.sdlc` doesn't export any fields.

## Component health

`otelcol.receiver.sdlc` is reported as unhealthy if its configuration is invalid.
Delivery failures are logged and retried.
Watcher startup failures are logged and retried.

## Debug information

`otelcol.receiver.sdlc` doesn't expose component-specific debug information.

## Debug metrics

`otelcol.receiver.sdlc` doesn't expose component-specific debug metrics.

## Examples

The following examples show how to send workload events to a local debug exporter, a custom
OTLP/HTTP endpoint, or a Grafana Cloud OTLP/HTTP endpoint.

### Log events locally

This example logs workload events with the OpenTelemetry debug exporter:

```alloy
otelcol.receiver.sdlc "default" {
  cluster_name = "production-eu"

  clustering {
    enabled = true
  }

  output {
    logs = [otelcol.exporter.debug.rollouts.input]
  }
}

otelcol.exporter.debug "rollouts" {
  verbosity = "detailed"
}
```

### Send events to a custom OTLP/HTTP endpoint

This example sends workload events to a configurable OTLP/HTTP endpoint:

```alloy
otelcol.receiver.sdlc "default" {
  cluster_name = sys.env("K8S_CLUSTER_NAME")

  output {
    logs = [otelcol.exporter.otlphttp.rollout_api.input]
  }
}

otelcol.exporter.otlphttp "rollout_api" {
  client {
    endpoint = sys.env("ROLLOUT_OTLP_ENDPOINT")
    auth     = otelcol.auth.basic.rollout_api.handler
  }

  retry_on_failure {
    max_elapsed_time = "0s"
  }
}

otelcol.auth.basic "rollout_api" {
  client_auth {
    username = sys.env("SDLC_STACK_ID")
    password = sys.env("SDLC_CAP_TOKEN")
  }
}
```

For the SDLC prototype ingester, set `ROLLOUT_OTLP_ENDPOINT` to a base URL that
includes `/workloads`, such as `http://localhost:4318/workloads` for local testing.
Set `SDLC_STACK_ID` to the target Grafana Cloud stack ID and `SDLC_CAP_TOKEN` to a
Grafana Cloud access policy token with `traces:write`. The policy can have one stack
realm matching that stack, or one org realm for its owning organization.
Use HTTPS when sending the token over a network.
The exporter sends requests to `<ROLLOUT_OTLP_ENDPOINT>/v1/logs`.
To use a different path, set the exporter's `logs_endpoint` argument to the complete URL.

The endpoint is scoped to the `rollout_api` exporter.
Only this receiver is connected to that exporter, so the endpoint doesn't affect other
telemetry pipelines in the same {{< param "PRODUCT_NAME" >}} configuration.

When {{< param "PRODUCT_NAME" >}} runs in Kubernetes, the endpoint must be reachable from the
{{< param "PRODUCT_NAME" >}} Pod.
An endpoint on `localhost` refers to the Pod itself, not to the workstation running `kubectl`.

The component watches resources in all namespaces regardless of the namespace where
{{< param "PRODUCT_NAME" >}} runs.
The service account must have the cluster-scoped permissions described in
[Kubernetes permissions](#kubernetes-permissions).

For a complete custom endpoint configuration, use
`example/sdlc/local-api.alloy`.

### Send events to Grafana Cloud

This example sends workload events to the SDLC prototype ingester at `/workloads/v1/logs` using a Grafana Cloud access policy token:

```alloy
otelcol.receiver.sdlc "default" {
  cluster_name = sys.env("K8S_CLUSTER_NAME")

  clustering {
    enabled = true
  }

  output {
    logs = [otelcol.exporter.otlphttp.grafana_cloud.input]
  }
}

otelcol.exporter.otlphttp "grafana_cloud" {
  client {
    endpoint = sys.env("GRAFANA_CLOUD_OTLP_ENDPOINT")
    auth     = otelcol.auth.basic.grafana_cloud.handler
  }

  retry_on_failure {
    max_elapsed_time = "0s"
  }

  sending_queue {
    block_on_overflow = true
    num_consumers     = 1
    storage           = otelcol.storage.file.rollouts.handler
  }
}

otelcol.auth.basic "grafana_cloud" {
  client_auth {
    username = sys.env("GRAFANA_CLOUD_STACK_ID")
    password = sys.env("GRAFANA_CLOUD_API_KEY")
  }
}

otelcol.storage.file "rollouts" {
  fsync = true
}
```

Set the following environment variables:

* `K8S_CLUSTER_NAME`: Human-readable name of the Kubernetes cluster.
* `GRAFANA_CLOUD_OTLP_ENDPOINT`: Ingester base URL including `/workloads`, for example `https://sdlc.example.com/workloads`.
  `otelcol.exporter.otlphttp` appends `/v1/logs`, producing `/workloads/v1/logs`.
* `GRAFANA_CLOUD_STACK_ID`: Grafana Cloud stack ID used as the basic authentication username.
  Use the target stack ID, not a Loki tenant or instance ID.
* `GRAFANA_CLOUD_API_KEY`: Grafana Cloud access policy token with `traces:write` and one stack realm matching `GRAFANA_CLOUD_STACK_ID`, or one org realm for the organization that owns that stack.

The prototype ingester validates the token. Events carry no stack ID, so the endpoint
must be specific to the target stack.
For an org-wide token, the ingester additionally checks the target stack's ownership
against Auth Cache. It rejects requests for a stack owned by another organization.
The ingester needs `AUTH_CACHE_URL` configured for org-wide tokens; no additional
CAP scopes beyond `traces:write` are required.
Use a token from the same environment as the ingester's Auth API.

This example configures retries and a persistent sending queue in the exporter.
For exporter options, refer to [`otelcol.exporter.otlphttp`](../otelcol.exporter.otlphttp/).

For a reusable opt-in custom component, use the module in `example/sdlc/module.alloy`.
Importing the file only defines the custom component; instantiate `deployment_rollouts` to start the watcher.
For a complete Grafana Cloud configuration, use `example/sdlc/grafana-cloud.alloy`.
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.receiver.sdlc` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)


{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
