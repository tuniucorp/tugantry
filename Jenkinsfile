// Model- and registry-agnostic Jenkins Kubernetes/Kaniko release pipeline for TuGantry.
// Builds platform images and optional modular sidecar workers without embedding
// private registry hostnames or credentials in source control.

def renderHostAliases(String raw) {
  def entries = (raw ?: '').split(',').collect { it.trim() }.findAll { it.contains('=') }
  if (!entries) {
    return ''
  }
  def byIp = [:]
  entries.each { entry ->
    def parts = entry.split('=', 2)
    def host = parts[0].trim()
    def ip = parts[1].trim()
    if (host && ip) {
      byIp[ip] = (byIp[ip] ?: []) + [host]
    }
  }
  if (byIp.isEmpty()) {
    return ''
  }
  def lines = ['  hostAliases:']
  byIp.each { ip, hosts ->
    lines << "    - ip: \"${ip}\""
    lines << '      hostnames:'
    hosts.unique().each { h ->
      lines << "        - \"${h}\""
    }
  }
  return lines.join('\n')
}

def extractRegistryHost(String ref) {
  def clean = (ref ?: '').trim()
  if (!clean) {
    return ''
  }
  def first = clean.tokenize('/')[0]
  return (first.contains('.') || first.contains(':')) ? first : ''
}

def shellQuote(String value) {
  return "'" + (value ?: '').replace("'", "'\\''") + "'"
}

def resolveSelectedComponents() {
  def platformList = [
    'tugantry-backend',
    'tugantry-frontend',
    'tugantry-runtime-pi',
    'tugantry-runtime-codex',
    'tugantry-browser',
  ]
  def workerList = [
    'tugantry-markitdown-worker',
    'tugantry-chart-worker',
    'tugantry-media-worker',
    'tugantry-ocr-adapter',
    'tugantry-qichacha-worker',
    'tugantry-gcx-worker',
    'tugantry-video-index-worker',
    'tugantry-xiaohongshu-worker',
  ]
  if (params.INCLUDE_WECOM_WORKER) {
    workerList << 'tugantry-wecom-worker'
  }
  switch (params.BUILD_SCOPE) {
    case 'platform':
      return platformList
    case 'workers':
      return workerList
    case 'custom':
      def parsed = (params.CUSTOM_COMPONENTS ?: '')
        .split(',')
        .collect { it.trim() }
        .findAll { it }
      if (!parsed) {
        error('BUILD_SCOPE=custom requires CUSTOM_COMPONENTS to list at least one image name')
      }
      return parsed
    default:
      return platformList + workerList
  }
}

def buildComponentSpecs(String gitCommit, String workerTag) {
  def arch = params.TARGET_PLATFORM == 'linux/arm64' ? 'arm64' : 'amd64'
  def targetPlatform = params.TARGET_PLATFORM ?: 'linux/amd64'
  def platformArgs = [
    TARGETARCH            : arch,
    RUNTIME_IMAGE_PLATFORM: targetPlatform,
    MEDIA_IMAGE_PLATFORM  : targetPlatform,
    ADAPTER_IMAGE_PLATFORM: targetPlatform,
  ]
  def commonMirrors = [
    DEBIAN_MIRROR          : params.DEBIAN_MIRROR,
    DEBIAN_SECURITY_MIRROR : params.DEBIAN_SECURITY_MIRROR,
    NPM_REGISTRY           : params.NPM_REGISTRY,
    PYPI_INDEX             : params.PYPI_INDEX,
    PYPI_FALLBACK_INDEX    : params.PYPI_FALLBACK_INDEX,
    PYPI_NO_PROXY          : params.PYPI_NO_PROXY,
    GOPROXY                : params.GOPROXY,
    ALPINE_MIRROR          : params.ALPINE_MIRROR,
    UBUNTU_MIRROR          : params.UBUNTU_MIRROR,
    NODE_BASE_IMAGE        : params.NODE_BASE_IMAGE,
    NODE_ALPINE_IMAGE      : params.NODE_ALPINE_IMAGE,
    PYTHON_BASE_IMAGE      : params.PYTHON_BASE_IMAGE,
    GO_IMAGE               : params.GO_IMAGE,
    GO_BOOKWORM_IMAGE      : params.GO_BOOKWORM_IMAGE,
    DISTROLESS_IMAGE       : params.DISTROLESS_IMAGE,
    PLAYWRIGHT_IMAGE       : params.PLAYWRIGHT_IMAGE,
    FFMPEG_IMAGE           : params.FFMPEG_IMAGE,
  ]

  return [
    'tugantry-backend': [
      context        : 'backend',
      dockerfile     : 'backend/Dockerfile',
      tag            : params.IMAGE_TAG,
      cacheCopyLayers: true,
      argKeys        : ['TARGETARCH', 'GO_IMAGE', 'DISTROLESS_IMAGE', 'ALPINE_MIRROR', 'GOPROXY'],
      extraArgs      : [FRP_ARCHIVE_URL: params.FRP_ARCHIVE_URL],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-frontend': [
      context        : 'frontend',
      dockerfile     : 'frontend/Dockerfile',
      tag            : params.IMAGE_TAG,
      cacheCopyLayers: true,
      argKeys        : ['NODE_ALPINE_IMAGE', 'NPM_REGISTRY'],
      extraArgs      : [RELEASE_VERSION: gitCommit ?: params.IMAGE_TAG],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-runtime-pi': [
      context        : '.',
      dockerfile     : 'runtime/Dockerfile',
      tag            : params.IMAGE_TAG,
      cacheCopyLayers: false,
      argKeys        : ['TARGETARCH', 'RUNTIME_IMAGE_PLATFORM', 'PYTHON_BASE_IMAGE', 'GO_BOOKWORM_IMAGE', 'NODE_BASE_IMAGE', 'DEBIAN_MIRROR', 'NPM_REGISTRY', 'PYPI_INDEX', 'GOPROXY'],
      extraArgs      : [RUNTIME_ENGINE: 'pi'],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-runtime-codex': [
      context        : '.',
      dockerfile     : 'runtime/Dockerfile',
      tag            : params.IMAGE_TAG,
      cacheCopyLayers: false,
      argKeys        : ['TARGETARCH', 'RUNTIME_IMAGE_PLATFORM', 'PYTHON_BASE_IMAGE', 'GO_BOOKWORM_IMAGE', 'NODE_BASE_IMAGE', 'DEBIAN_MIRROR', 'NPM_REGISTRY', 'PYPI_INDEX', 'GOPROXY'],
      extraArgs      : [RUNTIME_ENGINE: 'codex'],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-browser': [
      context        : '.',
      dockerfile     : 'browser/Dockerfile',
      tag            : params.IMAGE_TAG,
      cacheCopyLayers: true,
      argKeys        : ['PLAYWRIGHT_IMAGE', 'NPM_REGISTRY', 'UBUNTU_MIRROR'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-markitdown-worker': [
      context        : '.',
      dockerfile     : 'workers/markitdown-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['NODE_BASE_IMAGE', 'PYTHON_BASE_IMAGE', 'PYPI_INDEX', 'PYPI_FALLBACK_INDEX'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-chart-worker': [
      context        : '.',
      dockerfile     : 'workers/chart-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['NODE_BASE_IMAGE', 'DEBIAN_MIRROR', 'NPM_REGISTRY'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-media-worker': [
      context        : '.',
      dockerfile     : 'workers/media-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['MEDIA_IMAGE_PLATFORM', 'NODE_BASE_IMAGE', 'FFMPEG_IMAGE'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-ocr-adapter': [
      context        : '.',
      dockerfile     : 'workers/ocr-adapter/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['ADAPTER_IMAGE_PLATFORM', 'NODE_BASE_IMAGE', 'PYTHON_BASE_IMAGE', 'PYPI_INDEX', 'PYPI_FALLBACK_INDEX', 'PYPI_NO_PROXY'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-qichacha-worker': [
      context        : '.',
      dockerfile     : 'workers/qichacha-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['NODE_BASE_IMAGE', 'NPM_REGISTRY'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-gcx-worker': [
      context        : '.',
      dockerfile     : 'workers/gcx-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['TARGETARCH', 'NODE_BASE_IMAGE', 'DEBIAN_MIRROR'],
      extraArgs      : [GCX_ARCHIVE_URL: params.GCX_ARCHIVE_URL],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-video-index-worker': [
      context        : '.',
      dockerfile     : 'workers/video-index-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['MEDIA_IMAGE_PLATFORM', 'NODE_BASE_IMAGE', 'FFMPEG_IMAGE'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-xiaohongshu-worker': [
      context        : '.',
      dockerfile     : 'workers/xiaohongshu-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: true,
      argKeys        : ['NODE_BASE_IMAGE', 'DEBIAN_MIRROR'],
      extraArgs      : [
        PYPI_INDEX_URL         : params.PYPI_INDEX,
        PYPI_FALLBACK_INDEX_URL: params.PYPI_FALLBACK_INDEX,
        CAMOUFOX_BROWSER_BASE  : params.CAMOUFOX_BROWSER_BASE,
      ],
      allArgs        : platformArgs + commonMirrors,
    ],
    'tugantry-wecom-worker': [
      context        : '.',
      dockerfile     : 'workers/wecom-worker/Dockerfile',
      tag            : workerTag,
      cacheCopyLayers: false,
      argKeys        : ['NODE_BASE_IMAGE', 'DEBIAN_MIRROR', 'DEBIAN_SECURITY_MIRROR', 'NPM_REGISTRY'],
      extraArgs      : [:],
      allArgs        : platformArgs + commonMirrors,
    ],
  ]
}

def withRegistryCredentials(String targetHost, String targetCredId, String pullHost, String pullCredId, Closure body) {
  def creds = []
  if (params.PUSH_IMAGES && targetHost && targetCredId) {
    creds << usernamePassword(credentialsId: targetCredId, usernameVariable: 'TARGET_REG_USER', passwordVariable: 'TARGET_REG_PASS')
  }
  if (pullHost && pullCredId) {
    creds << usernamePassword(credentialsId: pullCredId, usernameVariable: 'PULL_REG_USER', passwordVariable: 'PULL_REG_PASS')
  }
  if (creds) {
    withCredentials(creds) { body() }
  } else {
    body()
  }
}

def runKanikoComponent(String containerName, String name, Map spec, String registryPrefix) {
  def destination = registryPrefix ? "${registryPrefix}/${name}:${spec.tag}" : "local/${name}:${spec.tag}"
  def digestPath = "${env.WORKSPACE}/.release/digests/${name}"
  def targetHost = extractRegistryHost(registryPrefix)
  def pullHost = (params.PULL_REGISTRY_HOST ?: '').trim()
  def cacheRepoBase = (params.KANIKO_CACHE_REPO ?: '').trim().replaceAll('/+$', '')

  def buildArgFlags = []
  spec.argKeys.each { key ->
    def v = (spec.allArgs[key] ?: '').trim()
    if (v) {
      buildArgFlags << "--build-arg=${key}=${shellQuote(v)}"
    }
  }
  spec.extraArgs.each { key, val ->
    def v = (val ?: '').trim()
    if (v) {
      buildArgFlags << "--build-arg=${key}=${shellQuote(v)}"
    }
  }

  def kanikoArgs = [
    "--context=dir://${env.WORKSPACE}/${spec.context == '.' ? '' : spec.context}".replaceAll('/+$', ''),
    "--dockerfile=${env.WORKSPACE}/${spec.dockerfile}",
    "--destination=${destination}",
    "--digest-file=${digestPath}",
    '--skip-unused-stages=true',
    '--cleanup',
  ] + buildArgFlags

  if (!params.PUSH_IMAGES) {
    kanikoArgs << '--no-push'
  }
  if (cacheRepoBase) {
    kanikoArgs << '--cache=true'
    kanikoArgs << "--cache-repo=${cacheRepoBase}/${name}"
    kanikoArgs << '--cache-ttl=168h'
    kanikoArgs << '--cache-run-layers=true'
    kanikoArgs << "--cache-copy-layers=${spec.cacheCopyLayers}"
    if (!params.PUSH_IMAGES) {
      kanikoArgs << '--no-push-cache'
    }
  }

  def execCmd = "/kaniko/executor ${kanikoArgs.join(' ')}"

  container(name: containerName, shell: '/busybox/sh') {
    withRegistryCredentials(targetHost, (params.REGISTRY_CREDENTIALS_ID ?: '').trim(), pullHost, (params.PULL_REGISTRY_CREDENTIALS_ID ?: '').trim()) {
      sh """#!/busybox/sh
set -eu
set +x
mkdir -p /kaniko/.docker "\$(dirname ${shellQuote(digestPath)})"
TARGET_HOST=${shellQuote(targetHost)}
PULL_HOST=${shellQuote(pullHost)}
auth_entries=""
if [ -n "\${TARGET_HOST:-}" ] && [ -n "\${TARGET_REG_USER:-}" ]; then
  t_auth="\$(printf '%s:%s' "\$TARGET_REG_USER" "\$TARGET_REG_PASS" | base64 | tr -d '\\n')"
  auth_entries="\\"\${TARGET_HOST}\\":{\\"auth\\":\\"\${t_auth}\\"}"
  unset t_auth
fi
if [ -n "\${PULL_HOST:-}" ] && [ -n "\${PULL_REG_USER:-}" ] && [ "\${PULL_HOST}" != "\${TARGET_HOST:-}" ]; then
  p_auth="\$(printf '%s:%s' "\$PULL_REG_USER" "\$PULL_REG_PASS" | base64 | tr -d '\\n')"
  if [ -n "\$auth_entries" ]; then auth_entries="\${auth_entries},"; fi
  auth_entries="\${auth_entries}\\"\${PULL_HOST}\\":{\\"auth\\":\\"\${p_auth}\\"}"
  unset p_auth
fi
printf '{"auths":{%s}}\\n' "\$auth_entries" > /kaniko/.docker/config.json
unset auth_entries
set -x
${execCmd}
"""
    }
  }
}

def hostAliasesBlock = renderHostAliases(params.K8S_HOST_ALIASES)
def serviceAccount = params.K8S_SERVICE_ACCOUNT?.trim() ?: 'jenkins'
def inboundImage = params.INBOUND_AGENT_IMAGE?.trim() ?: 'jenkins/inbound-agent:jdk21'
def kanikoImage = params.KANIKO_IMAGE?.trim() ?: 'gcr.io/kaniko-project/executor:debug'

def kanikoContainersYaml = (1..5).collect { idx ->
  """    - name: kaniko-${idx}
      image: ${kanikoImage}
      imagePullPolicy: IfNotPresent
      securityContext:
        runAsUser: 0
        runAsGroup: 0
        privileged: true
        allowPrivilegeEscalation: true
      command: ["/busybox/cat"]
      tty: true
      workingDir: /home/jenkins/agent"""
}.join('\n')

def podYaml = """apiVersion: v1
kind: Pod
spec:
  serviceAccountName: ${serviceAccount}
${hostAliasesBlock}
  containers:
    - name: jnlp
      image: ${inboundImage}
      imagePullPolicy: IfNotPresent
      workingDir: /home/jenkins/agent
      resources:
        requests:
          cpu: 100m
          memory: 256Mi
${kanikoContainersYaml}
"""

pipeline {
  agent {
    kubernetes {
      defaultContainer 'jnlp'
      yaml podYaml
    }
  }
  options {
    timestamps()
    disableConcurrentBuilds()
    timeout(time: 90, unit: 'MINUTES')
  }
  parameters {
    string(name: 'REGISTRY_PREFIX', defaultValue: '', description: 'Target OCI registry/namespace prefix (for example <cr-domain>/tugantry). Required when PUSH_IMAGES=true.')
    string(name: 'REGISTRY_CREDENTIALS_ID', defaultValue: 'tugantry-registry-credentials', description: 'Jenkins Username/Password credentials ID permitted to push to REGISTRY_PREFIX.')
    string(name: 'IMAGE_TAG', defaultValue: 'latest', description: 'Tag applied to TuGantry platform images.')
    string(name: 'WORKER_IMAGE_TAG', defaultValue: '', description: 'Optional tag override for worker images (defaults to IMAGE_TAG when blank).')
    choice(name: 'BUILD_SCOPE', choices: ['all', 'platform', 'workers', 'custom'], description: 'Build all (platform + 8 workers), platform (5 core), workers, or CUSTOM_COMPONENTS.')
    booleanParam(name: 'INCLUDE_WECOM_WORKER', defaultValue: false, description: 'Include tugantry-wecom-worker in all/workers builds (false omits long-lived WeCom gateway worker).')
    string(name: 'CUSTOM_COMPONENTS', defaultValue: '', description: 'Comma-separated image names when BUILD_SCOPE=custom (e.g. tugantry-backend,tugantry-xiaohongshu-worker).')
    booleanParam(name: 'PUSH_IMAGES', defaultValue: true, description: 'Push built images to REGISTRY_PREFIX (uncheck for dry-run verification with --no-push).')
    choice(name: 'TARGET_PLATFORM', choices: ['linux/amd64', 'linux/arm64'], description: 'Target container CPU architecture.')
    string(name: 'KANIKO_CACHE_REPO', defaultValue: '', description: 'Optional Kaniko layer cache repository prefix (leave blank for registries like Volcengine CR without pre-created cache repos).')
    string(name: 'PULL_REGISTRY_HOST', defaultValue: '', description: 'Optional private mirror registry hostname for pulling base/Kaniko images.')
    string(name: 'PULL_REGISTRY_CREDENTIALS_ID', defaultValue: '', description: 'Optional Jenkins credentials ID for PULL_REGISTRY_HOST.')
    string(name: 'K8S_SERVICE_ACCOUNT', defaultValue: 'jenkins', description: 'Kubernetes ServiceAccount for Jenkins agent pods.')
    string(name: 'INBOUND_AGENT_IMAGE', defaultValue: 'jenkins/inbound-agent:jdk21', description: 'Jenkins jnlp inbound-agent container image.')
    string(name: 'KANIKO_IMAGE', defaultValue: 'gcr.io/kaniko-project/executor:debug', description: 'Kaniko executor container image.')
    string(name: 'K8S_HOST_ALIASES', defaultValue: '', description: 'Optional comma-separated host=ip entries injected into agent Pod hostAliases.')
    string(name: 'NODE_BASE_IMAGE', defaultValue: '', description: 'Optional NODE_BASE_IMAGE build-arg override (Node Debian slim).')
    string(name: 'NODE_ALPINE_IMAGE', defaultValue: '', description: 'Optional NODE_ALPINE_IMAGE build-arg override for frontend.')
    string(name: 'PYTHON_BASE_IMAGE', defaultValue: '', description: 'Optional PYTHON_BASE_IMAGE build-arg override.')
    string(name: 'GO_IMAGE', defaultValue: '', description: 'Optional GO_IMAGE build-arg override for backend.')
    string(name: 'GO_BOOKWORM_IMAGE', defaultValue: '', description: 'Optional GO_BOOKWORM_IMAGE build-arg override for runtime.')
    string(name: 'DISTROLESS_IMAGE', defaultValue: '', description: 'Optional DISTROLESS_IMAGE build-arg override for backend.')
    string(name: 'PLAYWRIGHT_IMAGE', defaultValue: '', description: 'Optional PLAYWRIGHT_IMAGE build-arg override for browser.')
    string(name: 'FFMPEG_IMAGE', defaultValue: '', description: 'Optional FFMPEG_IMAGE build-arg override for media/video-index.')
    string(name: 'DEBIAN_MIRROR', defaultValue: '', description: 'Optional DEBIAN_MIRROR build-arg override.')
    string(name: 'DEBIAN_SECURITY_MIRROR', defaultValue: '', description: 'Optional DEBIAN_SECURITY_MIRROR build-arg override for wecom-worker.')
    string(name: 'ALPINE_MIRROR', defaultValue: '', description: 'Optional ALPINE_MIRROR build-arg override for backend.')
    string(name: 'UBUNTU_MIRROR', defaultValue: '', description: 'Optional UBUNTU_MIRROR build-arg override for browser.')
    string(name: 'NPM_REGISTRY', defaultValue: '', description: 'Optional NPM_REGISTRY build-arg override.')
    string(name: 'PYPI_INDEX', defaultValue: '', description: 'Optional PYPI_INDEX build-arg override.')
    string(name: 'PYPI_FALLBACK_INDEX', defaultValue: '', description: 'Optional PYPI_FALLBACK_INDEX build-arg override.')
    string(name: 'PYPI_NO_PROXY', defaultValue: '', description: 'Optional PYPI_NO_PROXY build-arg override.')
    string(name: 'GOPROXY', defaultValue: '', description: 'Optional GOPROXY build-arg override.')
    string(name: 'FRP_ARCHIVE_URL', defaultValue: '', description: 'Optional mirrored frp archive URL for backend/Dockerfile.')
    string(name: 'GCX_ARCHIVE_URL', defaultValue: '', description: 'Optional mirrored gcx archive URL for workers/gcx-worker/Dockerfile.')
    string(name: 'CAMOUFOX_BROWSER_BASE', defaultValue: '', description: 'Optional mirrored Camoufox release base URL for workers/xiaohongshu-worker/Dockerfile.')
  }

  stages {
    stage('Prepare') {
      steps {
        script {
          def registryPrefix = (params.REGISTRY_PREFIX ?: '').trim().replaceAll('/+$', '')
          if (params.PUSH_IMAGES && !registryPrefix) {
            error('REGISTRY_PREFIX is required when PUSH_IMAGES=true')
          }
          env.EFFECTIVE_REGISTRY_PREFIX = registryPrefix
          env.EFFECTIVE_WORKER_TAG = (params.WORKER_IMAGE_TAG ?: '').trim() ?: params.IMAGE_TAG

          sh 'rm -rf .release && mkdir -p .release/digests && sh scripts/prepare-frontend-build-context.sh'
          def gitCommit = sh(script: 'git rev-parse HEAD 2>/dev/null || echo unknown', returnStdout: true).trim()
          env.TUGANTRY_GIT_COMMIT = gitCommit

          def selected = resolveSelectedComponents()
          def specs = buildComponentSpecs(gitCommit, env.EFFECTIVE_WORKER_TAG)
          selected.each { name ->
            if (!specs.containsKey(name)) {
              error("Unknown component '${name}'. Valid components: ${specs.keySet().join(', ')}")
            }
          }
          env.SELECTED_COMPONENTS = selected.join(',')
          echo "TuGantry Jenkins release plan: commit=${gitCommit}, registry=${registryPrefix ?: 'dry-run'}, imageTag=${params.IMAGE_TAG}, workerTag=${env.EFFECTIVE_WORKER_TAG}, components=${env.SELECTED_COMPONENTS}"
        }
      }
    }

    stage('Build & Push Images') {
      steps {
        script {
          def selected = (env.SELECTED_COMPONENTS ?: '').tokenize(',')
          def specs = buildComponentSpecs(env.TUGANTRY_GIT_COMMIT, env.EFFECTIVE_WORKER_TAG)
          def waves = [
            ['tugantry-backend', 'tugantry-frontend', 'tugantry-browser', 'tugantry-gcx-worker', 'tugantry-chart-worker'],
            ['tugantry-qichacha-worker', 'tugantry-markitdown-worker', 'tugantry-media-worker', 'tugantry-video-index-worker', 'tugantry-ocr-adapter'],
            ['tugantry-runtime-pi', 'tugantry-runtime-codex', 'tugantry-xiaohongshu-worker', 'tugantry-wecom-worker'],
          ]
          def handled = [] as Set

          waves.eachWithIndex { wave, waveIdx ->
            def targets = wave.findAll { selected.contains(it) }
            if (targets) {
              handled.addAll(targets)
              def branches = [:]
              targets.eachWithIndex { name, slot ->
                def slotName = "kaniko-${slot + 1}"
                branches[name] = {
                  runKanikoComponent(slotName, name, specs[name], env.EFFECTIVE_REGISTRY_PREFIX)
                }
              }
              stage("Wave ${waveIdx + 1}") {
                parallel branches
              }
            }
          }

          def leftovers = selected.findAll { !handled.contains(it) }
          if (leftovers) {
            error("Unhandled components: ${leftovers.join(', ')}")
          }
        }
      }
    }

    stage('Record Release Manifest') {
      steps {
        script {
          def selected = (env.SELECTED_COMPONENTS ?: '').tokenize(',')
          def specs = buildComponentSpecs(env.TUGANTRY_GIT_COMMIT, env.EFFECTIVE_WORKER_TAG)
          def prefix = env.EFFECTIVE_REGISTRY_PREFIX ?: 'local'
          def lines = [
            "commit=${env.TUGANTRY_GIT_COMMIT}",
            "registry_prefix=${prefix}",
            "image_tag=${params.IMAGE_TAG}",
            "worker_image_tag=${env.EFFECTIVE_WORKER_TAG}",
            "pushed=${params.PUSH_IMAGES}",
          ]
          selected.each { name ->
            def digestFile = ".release/digests/${name}"
            def digest = fileExists(digestFile) ? readFile(digestFile).trim() : ''
            lines << "${name}=${prefix}/${name}:${specs[name].tag}@${digest}"
          }
          writeFile file: '.release/release-manifest.txt', text: lines.join('\n') + '\n'
          archiveArtifacts artifacts: '.release/release-manifest.txt,.release/digests/*', allowEmptyArchive: true
        }
      }
    }
  }
}
