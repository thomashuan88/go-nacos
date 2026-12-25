// Jenkins init hook: provision the CI credential and pipeline job on first start.
// Safe to run on every start (everything is idempotent).
import com.cloudbees.plugins.credentials.CredentialsScope
import com.cloudbees.plugins.credentials.SystemCredentialsProvider
import com.cloudbees.plugins.credentials.domains.Domain
import hudson.util.Secret
import jenkins.model.Jenkins
import org.jenkinsci.plugins.plaincredentials.impl.StringCredentialsImpl

def log = { String msg -> println "[ci-bootstrap] ${msg}" }

// 1. PostgreSQL password used by the Deploy stage.
//    DB_PASSWORD is injected into the Jenkins container from the gitignored .env
//    (see the jenkins docker-compose setup). It is stored encrypted in Jenkins.
def store = SystemCredentialsProvider.getInstance().getStore()
def hasDbCredential = store.getCredentials(Domain.global()).any { it.id == 'db-password' }
if (!hasDbCredential) {
    def dbPassword = System.getenv('DB_PASSWORD')
    if (dbPassword && dbPassword != 'change-me') {
        store.addCredentials(Domain.global(), new StringCredentialsImpl(
            CredentialsScope.GLOBAL,
            'db-password',
            'PostgreSQL password for userdb (go-nacos deploy)',
            Secret.fromString(dbPassword)))
        log 'created credential db-password'
    } else {
        log 'WARNING: DB_PASSWORD is not set; credential db-password was not created'
    }
} else {
    log 'credential db-password already exists'
}

// 2. Pipeline job from SCM (Jenkinsfile in the repository root).
def jobName = 'go-nacos-cicd'
if (Jenkins.instance.getItem(jobName) == null) {
    def jobXml = new File('/opt/ci/jenkins/job-config.xml')
    if (jobXml.exists()) {
        Jenkins.instance.createProjectFromXML(jobName, new ByteArrayInputStream(jobXml.bytes))
        log "created pipeline job ${jobName}"
    } else {
        log "WARNING: ${jobXml} not found; pipeline job was not created"
    }
} else {
    log "pipeline job ${jobName} already exists"
}
