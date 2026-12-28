package imagebuilds

import (
	"github.com/dana-team/capp-backend/internal/resources/consts"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
)

// GitWebhookFromAnnotations reads the Git webhook Secret reference from annotations.
func GitWebhookFromAnnotations(annotations map[string]string) *api.GitWebhook {
	secretName := annotations[consts.ImageBuildGitWebhookSecretNameAnnotation]
	if secretName == "" {
		return nil
	}
	return &api.GitWebhook{
		SecretName: secretName,
		SecretKey:  annotations[consts.ImageBuildGitWebhookSecretKeyAnnotation],
	}
}

// SetGitWebhookAnnotations stores or removes the Git webhook Secret reference.
func SetGitWebhookAnnotations(annotations map[string]string, webhook *api.GitWebhook) map[string]string {
	if annotations == nil {
		annotations = make(map[string]string)
	}
	delete(annotations, consts.ImageBuildGitWebhookSecretNameAnnotation)
	delete(annotations, consts.ImageBuildGitWebhookSecretKeyAnnotation)
	if webhook != nil {
		annotations[consts.ImageBuildGitWebhookSecretNameAnnotation] = webhook.SecretName
		annotations[consts.ImageBuildGitWebhookSecretKeyAnnotation] = webhook.SecretKey
	}
	return annotations
}
