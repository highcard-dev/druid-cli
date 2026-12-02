package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"github.com/highcard-dev/druid-cli/internal/core/services/registry"
	"github.com/highcard-dev/druid-cli/internal/utils"
	"github.com/highcard-dev/druid-cli/internal/utils/logger"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

var pushMinRAM string
var pushMinCPU string
var pushMinDisk string
var pushImage string
var pushScrollPorts []string
var pushPackMeta bool
var pushSmart bool
var pushCategory string
var pushPreserveReleaseManifest bool
var pushDisableTarReproducible bool

var PushCommand = &cobra.Command{
	Use:   "push [artifact] [dir]",
	Short: "Generate OCI Artifacts and push to a remote registry",
	Args:  cobra.MaximumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		credStore := loadRegistryStore()

		fullPath := currentWorkingDir()
		artifact := ""
		switch len(args) {
		case 1:
			if args[0] != "" {
				if _, err := os.Stat(filepath.Join(args[0], "scroll.yaml")); err == nil {
					fullPath = args[0]
				} else {
					artifact = args[0]
				}
			}
		case 2:
			artifact = args[0]
			fullPath = args[1]
		}

		scroll, err := domain.NewScroll(fullPath)

		if err != nil {
			return err
		}

		repo := scroll.Name
		tag := scroll.AppVersion

		if artifact != "" {
			repo, tag = utils.SplitArtifact(artifact)
		}

		logger.Log().Info("Pushing "+repo+":"+tag+" to registry", zap.String("path", fullPath))

		ociClient := registry.NewOciClient(credStore)
		if pushDisableTarReproducible {
			ociClient.DisableTarReproducible()
		}

		overrides := map[string]string{}
		if err := reproducibleCreatedAnnotation(overrides, os.Getenv("SOURCE_DATE_EPOCH")); err != nil {
			return err
		}
		if pushMinRAM != "" {
			overrides["gg.druid.scroll.minRam"] = pushMinRAM
		}
		if pushMinCPU != "" {
			overrides["gg.druid.scroll.minCpu"] = pushMinCPU
		}
		if pushMinDisk != "" {
			overrides["gg.druid.scroll.minDisk"] = pushMinDisk
		}
		if pushImage != "" {
			overrides["gg.druid.scroll.image"] = pushImage
		}
		if pushSmart {
			overrides["gg.druid.scroll.smart"] = "true"
		}
		if pushCategory != "" {
			overrides["gg.druid.scroll.category"] = pushCategory
		}
		for _, p := range pushScrollPorts {
			parts := strings.Split(p, "=")
			name := parts[0]
			port := "0"
			if len(parts) == 2 {
				port = parts[1]
			}
			overrides[fmt.Sprintf("gg.druid.scroll.port.%s", name)] = port
		}

		descriptor, err := ociClient.PushWithOptions(fullPath, repo, tag, overrides, pushPackMeta, &scroll.File, registry.TransferOptions{PreserveReleaseManifest: pushPreserveReleaseManifest})
		if err != nil {
			return err
		}

		logger.Log().Info("Pushed "+scroll.Name+" to registry", zap.String("path", fullPath))
		_, err = fmt.Fprintln(cmd.OutOrStdout(), repo+"@"+descriptor.Digest.String())
		return err
	},
}

// ORAS otherwise stamps the current time, making an identical CI rebuild a
// different immutable revision. Only explicitly reproducible builds override it.
func reproducibleCreatedAnnotation(annotations map[string]string, epoch string) error {
	if epoch == "" {
		return nil
	}
	seconds, err := strconv.ParseInt(epoch, 10, 64)
	if err != nil || seconds < 0 || seconds > 253402300799 {
		return fmt.Errorf("SOURCE_DATE_EPOCH must be a nonnegative Unix timestamp before year 10000")
	}
	annotations["org.opencontainers.image.created"] = time.Unix(seconds, 0).UTC().Format(time.RFC3339)
	return nil
}

func init() {
	RootCmd.AddCommand(PushCommand)
	PushCommand.Flags().StringVarP(&pushMinRAM, "min-ram", "r", pushMinRAM, "Minimum RAM required to run the application. (Will be added as a manifest annotation gg.druid.scroll.minRam)")
	PushCommand.Flags().StringVarP(&pushMinCPU, "min-cpu", "c", pushMinCPU, "Minimum CPU required to run the application. (Will be added as a manifest annotation gg.druid.scroll.minCpu)")
	PushCommand.Flags().StringVarP(&pushMinDisk, "min-disk", "d", pushMinDisk, "Minimum Disk required to run the application. (Will be added as a manifest annotation gg.druid.scroll.minDisk)")
	PushCommand.Flags().BoolVarP(&pushSmart, "smart", "s", false, "Indicates, if the scroll is able to run as a smart deployment (Will be added as a manifest annotation gg.druid.scroll.smart)")
	PushCommand.Flags().StringVar(&pushCategory, "category", pushCategory, "Category of the scroll. (Will be added as a manifest annotation gg.druid.scroll.category)")
	PushCommand.Flags().StringVarP(&pushImage, "image", "i", pushImage, "Image to use for the scroll. (Will be added as a manifest annotation gg.druid.scroll.image)")
	PushCommand.Flags().StringSliceVarP(&pushScrollPorts, "port", "p", pushScrollPorts, "Ports to expose. Format webserver=80, dns=53/udp or just minecraft (Will be added as a manifest annotation gg.druid.scroll.ports.<name>)")
	PushCommand.Flags().BoolVarP(&pushPackMeta, "pack-meta", "m", pushPackMeta, "Pack the meta folder into the scroll.")
	PushCommand.Flags().BoolVar(&pushPreserveReleaseManifest, "preserve-release-manifest", false, "Include the installed release manifest.json in this snapshot.")
	PushCommand.PersistentFlags().BoolVar(&pushDisableTarReproducible, "no-tar-reproducible", false, "Preserve file timestamps in pushed tar layers.")
}
