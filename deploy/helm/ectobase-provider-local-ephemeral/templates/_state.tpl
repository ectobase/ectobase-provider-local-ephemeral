{{/* What the volumeprovider may do with its records: (list $ <the namespace of its
ServiceAccount>). It is for the API server that has them. */}}
{{- define "local-ephemeral.stateRole" -}}
{{- $root := index . 0 -}}
{{- $name := printf "%s-volumeprovider-records" $root.Release.Name -}}
{{- $ns := index $root.Values.volumeprovider.flags "state-namespace" -}}
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: {{ $name }}
  namespace: {{ $ns }}
rules:
  - apiGroups: ["local-ephemeral.ectobase.dev"]
    resources: ["ephemeralvolumerecords"]
    verbs: ["get", "list", "create", "update", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: {{ $name }}
  namespace: {{ $ns }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: {{ $name }}
subjects:
  - kind: ServiceAccount
    name: {{ $root.Release.Name }}-volumeprovider
    namespace: {{ index . 1 }}
{{- end -}}
