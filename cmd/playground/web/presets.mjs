// Each bundled preset is one `helm template` render enabling a specific set
// of template libraries, so the config demonstrates that library's snippets.
const bundled = (id) => ({ config: `./presets/${id}.config.yaml`, resources: `./presets/${id}.resources.yaml`, schemas: './schemas.json' });

export const PRESETS = [
  { id: 'starter', label: 'Minimal starter', config: './starter.config.yaml', resources: './starter.resources.yaml', schemas: './schemas.json' },
  { id: 'crd', label: 'Custom CRD (any resource)', config: './crd.config.yaml', resources: './crd.resources.yaml', schemas: null },
  { id: 'ingress', label: 'Ingress', ...bundled('ingress') },
  { id: 'extend', label: 'Ingress · Custom snippet', ...bundled('extend') },
  { id: 'haptic-annotations', label: 'Ingress · HAPTIC', ...bundled('haptic-annotations') },
  { id: 'haproxytech', label: 'Ingress · HAProxyTech', ...bundled('haproxytech') },
  { id: 'haproxy-ingress', label: 'Ingress · HAProxy-Ingress', ...bundled('haproxy-ingress') },
  { id: 'nginx-ingress', label: 'Ingress · NGINX-Ingress', ...bundled('nginx-ingress') },
  { id: 'gateway', label: 'Gateway API', ...bundled('gateway') },
  { id: 'all', label: 'All libraries', ...bundled('all') },
];
