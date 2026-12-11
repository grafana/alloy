package component

import (
	"fmt"
	"strings"
	"time"

	"github.com/grafana/alloy/internal/component/prometheus/remote_write"
	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/grafana/alloy/internal/converter/internal/prometheusconvert/build"
	"github.com/grafana/alloy/syntax/alloytypes"
	prom_config "github.com/prometheus/prometheus/config"
	"github.com/prometheus/prometheus/storage/remote/azuread"
	"github.com/prometheus/prometheus/storage/remote/googleiam"
	"github.com/prometheus/sigv4"
)

func AppendPrometheusRemoteWrite(pb *build.PrometheusBlocks, globalConfig prom_config.GlobalConfig, remoteWriteConfigs []*prom_config.RemoteWriteConfig, label string) *remote_write.Exports {
	remoteWriteArgs := toRemotewriteArguments(globalConfig, remoteWriteConfigs)

	remoteWriteLabel := label
	if remoteWriteLabel == "" {
		remoteWriteLabel = "default"
	}

	if len(remoteWriteConfigs) > 0 {
		name := []string{"prometheus", "remote_write"}
		block := common.NewBlockWithOverride(name, remoteWriteLabel, remoteWriteArgs)

		names := []string{}
		for _, remoteWriteConfig := range remoteWriteConfigs {
			names = append(names, remoteWriteConfig.Name)
		}
		summary := fmt.Sprintf("Converted %d remote_write[s] %q into...", len(remoteWriteConfigs), strings.Join(names, ","))
		detail := fmt.Sprintf("	A prometheus.remote_write.%s component", remoteWriteLabel)
		pb.PrometheusRemoteWriteBlocks = append(pb.PrometheusRemoteWriteBlocks, build.NewPrometheusBlock(block, name, remoteWriteLabel, summary, detail))
	}

	return &remote_write.Exports{
		Receiver: common.ConvertAppendable{Expr: "prometheus.remote_write." + remoteWriteLabel + ".receiver"},
	}
}

func ValidateRemoteWriteConfig(remoteWriteConfig *prom_config.RemoteWriteConfig) diag.Diagnostics {
	var diags diag.Diagnostics

	diags.AddAll(common.ValidateHttpClientConfig(&remoteWriteConfig.HTTPClientConfig))
	return diags
}

func toRemotewriteArguments(globalConfig prom_config.GlobalConfig, remoteWriteConfigs []*prom_config.RemoteWriteConfig) *remote_write.Arguments {
	externalLabels := globalConfig.ExternalLabels.Map()
	if len(externalLabels) == 0 {
		externalLabels = nil
	}

	return &remote_write.Arguments{
		ExternalLabels: externalLabels,
		Endpoints:      getEndpointOptions(remoteWriteConfigs),
		WALOptions:     remote_write.DefaultWALOptions,
	}
}

func getEndpointOptions(remoteWriteConfigs []*prom_config.RemoteWriteConfig) []*remote_write.EndpointOptions {
	endpoints := make([]*remote_write.EndpointOptions, 0)

	for _, remoteWriteConfig := range remoteWriteConfigs {
		endpoint := &remote_write.EndpointOptions{
			Name:                 remoteWriteConfig.Name,
			URL:                  remoteWriteConfig.URL.String(),
			RemoteTimeout:        time.Duration(remoteWriteConfig.RemoteTimeout),
			Headers:              remoteWriteConfig.Headers,
			SendExemplars:        remoteWriteConfig.SendExemplars,
			SendNativeHistograms: remoteWriteConfig.SendNativeHistograms,
			ProtobufMessage:      string(remoteWriteConfig.ProtobufMessage),
			HTTPClientConfig:     common.ToHttpClientConfig(&remoteWriteConfig.HTTPClientConfig),
			QueueOptions:         toQueueOptions(&remoteWriteConfig.QueueConfig),
			MetadataOptions:      toMetadataOptions(&remoteWriteConfig.MetadataConfig),
			WriteRelabelConfigs:  ToAlloyRelabelConfigs(remoteWriteConfig.WriteRelabelConfigs),
			SigV4:                toSigV4(remoteWriteConfig.SigV4Config),
			AzureAD:              toAzureAD(remoteWriteConfig.AzureADConfig),
			GoogleIAM:            toGoogleIAM(remoteWriteConfig.GoogleIAMConfig),
			RoundRobinDNS:        remoteWriteConfig.RoundRobinDNS,
		}

		endpoints = append(endpoints, endpoint)
	}

	return endpoints
}

func toQueueOptions(queueConfig *prom_config.QueueConfig) *remote_write.QueueOptions {
	return &remote_write.QueueOptions{
		Capacity:          queueConfig.Capacity,
		MaxShards:         queueConfig.MaxShards,
		MinShards:         queueConfig.MinShards,
		MaxSamplesPerSend: queueConfig.MaxSamplesPerSend,
		BatchSendDeadline: time.Duration(queueConfig.BatchSendDeadline),
		MinBackoff:        time.Duration(queueConfig.MinBackoff),
		MaxBackoff:        time.Duration(queueConfig.MaxBackoff),
		RetryOnHTTP429:    queueConfig.RetryOnRateLimit,
		SampleAgeLimit:    time.Duration(queueConfig.SampleAgeLimit),
	}
}

func toMetadataOptions(metadataConfig *prom_config.MetadataConfig) *remote_write.MetadataOptions {
	return &remote_write.MetadataOptions{
		Send:              metadataConfig.Send,
		SendInterval:      time.Duration(metadataConfig.SendInterval),
		MaxSamplesPerSend: metadataConfig.MaxSamplesPerSend,
	}
}

// toSigV4 converts a Prometheus SigV4 config to an Alloy SigV4 config.
func toSigV4(sigv4Config *sigv4.SigV4Config) *remote_write.SigV4Config {
	if sigv4Config == nil {
		return nil
	}

	return &remote_write.SigV4Config{
		Region:             sigv4Config.Region,
		AccessKey:          sigv4Config.AccessKey,
		SecretKey:          alloytypes.Secret(sigv4Config.SecretKey),
		Profile:            sigv4Config.Profile,
		RoleARN:            sigv4Config.RoleARN,
		ExternalID:         sigv4Config.ExternalID,
		SessionName:        sigv4Config.SessionName,
		Tags:               sigv4Config.Tags,
		UseFIPSSTSEndpoint: sigv4Config.UseFIPSSTSEndpoint,
		ServiceName:        sigv4Config.ServiceName,
	}
}

// toGoogleIAM converts a Prometheus Google IAM config to an Alloy Google IAM config.
func toGoogleIAM(googleIAMConfig *googleiam.Config) *remote_write.GoogleIAMConfig {
	if googleIAMConfig == nil {
		return nil
	}

	return &remote_write.GoogleIAMConfig{
		CredentialsFile: googleIAMConfig.CredentialsFile,
	}
}

// toAzureAD converts a Prometheus AzureAD config to an Alloy AzureAD config.
func toAzureAD(azureADConfig *azuread.AzureADConfig) *remote_write.AzureADConfig {
	if azureADConfig == nil {
		return nil
	}

	res := &remote_write.AzureADConfig{
		Cloud: azureADConfig.Cloud,
	}

	res.Scope = azureADConfig.Scope

	if azureADConfig.ManagedIdentity != nil {
		res.ManagedIdentity = &remote_write.ManagedIdentityConfig{
			ClientID: azureADConfig.ManagedIdentity.ClientID,
		}
	}

	if azureADConfig.WorkloadIdentity != nil {
		res.WorkloadIdentity = &remote_write.WorkloadIdentityConfig{
			ClientID:      azureADConfig.WorkloadIdentity.ClientID,
			TenantID:      azureADConfig.WorkloadIdentity.TenantID,
			TokenFilePath: azureADConfig.WorkloadIdentity.TokenFilePath,
		}
	}

	if azureADConfig.OAuth != nil {
		res.OAuth = &remote_write.OAuthConfig{
			ClientID:     azureADConfig.OAuth.ClientID,
			ClientSecret: alloytypes.Secret(azureADConfig.OAuth.ClientSecret),
			TenantID:     azureADConfig.OAuth.TenantID,
		}
	}

	if azureADConfig.SDK != nil {
		res.SDK = &remote_write.SDKConfig{
			TenantID: azureADConfig.SDK.TenantID,
		}
	}

	return res
}
