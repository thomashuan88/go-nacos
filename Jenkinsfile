pipeline {
    agent any

    options {
        timestamps()
        disableConcurrentBuilds()
        buildDiscarder(logRotator(numToKeepStr: '10'))
        timeout(time: 30, unit: 'MINUTES')
    }

    environment {
        APP_NAME    = 'user-api'
        // Immutable, monotonic tag for every pipeline run.
        APP_VERSION = "1.0.${BUILD_NUMBER}"
        APP_IMAGE   = "user-api:1.0.${BUILD_NUMBER}"
    }

    stages {
        stage('Checkout') {
            steps {
                checkout scm
                sh '''
                    set -euo pipefail
                    echo "Commit: $(git rev-parse HEAD)"
                    echo "Branch: $(git rev-parse --abbrev-ref HEAD)"
                '''
            }
        }

        stage('Test') {
            steps {
                dir('app') {
                    sh '''
                        set -euo pipefail
                        go version
                        go vet ./...
                        go test ./... -count=1 -v
                    '''
                }
            }
        }

        stage('Build image') {
            steps {
                sh '''
                    set -euo pipefail
                    docker build --build-arg VERSION="${APP_VERSION}" -t "${APP_IMAGE}" app
                    minikube image load "${APP_IMAGE}" --overwrite
                    docker image inspect --format 'Built {{.RepoTags}} ({{.Id}})' "${APP_IMAGE}"
                '''
            }
        }

        stage('Deploy') {
            when {
                expression {
                    def branch = env.BRANCH_NAME ?: env.GIT_BRANCH ?: 'main'
                    return branch == 'main' || branch == 'origin/main'
                }
            }
            steps {
                withCredentials([string(credentialsId: 'db-password', variable: 'DB_PASSWORD')]) {
                    sh '''
                        set -euo pipefail
                        export APP_VERSION APP_IMAGE
                        ./scripts/deploy.sh api
                    '''
                }
            }
        }

        stage('Smoke test') {
            when {
                expression {
                    def branch = env.BRANCH_NAME ?: env.GIT_BRANCH ?: 'main'
                    return branch == 'main' || branch == 'origin/main'
                }
            }
            steps {
                sh './scripts/smoke-test.sh'
            }
        }
    }

    post {
        success {
            echo "Pipeline succeeded: ${APP_IMAGE} deployed to minikube."
        }
        failure {
            echo "Pipeline failed. Check the stage logs above."
        }
        always {
            sh 'docker image prune -f --filter "until=24h" >/dev/null 2>&1 || true'
        }
    }
}
