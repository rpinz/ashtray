#!/usr/bin/env bash
set -euo pipefail

: "${REAL_RRDTOOL:?Set REAL_RRDTOOL to a real rrdtool executable}"
: "${REAL_FPING:?Set REAL_FPING to a real fping executable}"
: "${PERL_GRAMMAR_LIB:?Set PERL_GRAMMAR_LIB to a Config::Grammar library directory}"
: "${PERL_HMAC_LIB:?Set PERL_HMAC_LIB to a Digest::HMAC_MD5 library directory}"
: "${PERL_DNS_LIB:?Set PERL_DNS_LIB to a Net::DNS library directory}"
: "${PERL_IRTT_LIB:?Set PERL_IRTT_LIB to a Path::Tiny library directory}"
: "${PERL_CGI_LIB:?Set PERL_CGI_LIB to a CGI.pm library directory}"
: "${PERLRRD_PERL:?Set PERLRRD_PERL to a Perl executable with RRDs available}"

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$root"
for executable in "$REAL_RRDTOOL" "$REAL_FPING" "$PERLRRD_PERL"; do
    [[ -x "$executable" ]] || { printf 'Not executable: %s\n' "$executable" >&2; exit 1; }
done
export PERL5LIB="$PERL_GRAMMAR_LIB:$PERL_HMAC_LIB:$PERL_DNS_LIB:$PERL_IRTT_LIB:$PERL_CGI_LIB${PERL5LIB:+:$PERL5LIB}"
unset SMOKEPING_SENDER_ORACLE_LIB
perl -MConfig::Grammar -MDigest::HMAC_MD5 -MLWP::UserAgent -MNet::DNS -MPath::Tiny -MCGI \
    -e 'printf "Perl=%s Config::Grammar=%s Digest::HMAC_MD5=%s LWP::UserAgent=%s Net::DNS=%s Path::Tiny=%s CGI=%s\n", $], $Config::Grammar::VERSION, $Digest::HMAC_MD5::VERSION, $LWP::UserAgent::VERSION, $Net::DNS::VERSION, $Path::Tiny::VERSION, $CGI::VERSION'
"$REAL_RRDTOOL" --version | sed -n '1p'
"$REAL_FPING" --version
"$PERLRRD_PERL" -MRRDs -e 1

output="$(mktemp)"
trap 'rm -f -- "$output"' EXIT
selector='Test(ConfigLinesAgainstPerlGrammar|FiltersAgainstSmokePing|PatternsAgainstSmokePing|MatchersAgainstSmokePing|MedianMatcherAgainstSmokePing|RatioMatchersAgainstSmokePing|ExpLossAgainstSmokePing|DynamicZeroRepliesAgainstBundledPerl|AnotherDNSAgainstPerl|AnotherSSHAgainstPerl|AnotherCurlAgainstPerl|EchoPingAgainstPerl|CurlProbeAgainstSmokePing|TCPPingProbeAgainstSmokePing|IRTTMetricsAndPerlOracle|SlaveWithPerlMaster|MasterWithPerlSender|PerlConfigDataParserAgainstPerl|PerlConfigDataParserStringsAgainstPerl|FetchPerlSenderConfigAgainstPerl|PerlMasterOverrideExtraction|PerlFPing6ConfigAgainstPerl|PerlRemoteAndNFSConfigAgainstPerl|PerlDNSConfigAgainstPerl|PerlAnotherDNSConfigAgainstPerl|PerlAnotherSSHConfigAgainstPerl|PerlSSHConfigAgainstPerl|PerlTCPPingConfigAgainstPerl|PerlTraceroutePingConfigAgainstPerl|PerlParsedExampleConfigWire|PerlParsedForkFamilyDefaults|PerlMasterConfigWireContract|PerlSenderConfigWireContract|GoConfigWireBoundaries|RawLogFormatAgainstPerl|PresentationTimeAgainstPerl|SmokeLossBackgroundAgainstPerl|SmokeOverviewLimitAgainstRRD|SmokeDetailLimitAgainstRRD|SmokeDetailLogBoundsAgainstRRD|RawLogPermissionsAndStoppedBackupRestore|RawLogRejectsNonRegularStorage|SmokePingDynamicRealRuntime|SmokePingReceiverRawLogs|SmokePingStoppedStateMigration|SmokePingArchivedPresentationWithoutReceiver|SmokeHistoryStatisticsAgainstPerl|BundledNativeExample|SerialSmoke.*)$'
selector="$selector|^TestPerlParsedForkBootstrap$|^TestPerlAlternateHierarchy(Construction|CollisionsAndUnknownNames)$|^TestPerlParsedAlternateHierarchies$|^TestOverviewReplyDeviationAgainstPerl$|^TestSmokeOverviewArchiveWidthAgainstPerl$|^TestSmokeOverviewOlderArchiveAgainstPerl$|^TestSmokeOverviewWidthUsesRealRRD$|^TestSmokeDetailGraphStatisticsAgainstPerl$|^TestSmokeCustomLossColorsAgainstPerl$|^TestPerlSender(BootstrapRunsDistributedBinary|BootstrapRejectedByGoReceiver|ResponseAndRetryContract|ExportReceiverRuntime|ExportStoppedRollback)$|^TestPerlExport(RealSenderDurableReplay|FPing6RealSender|FPingSourceRealSender|FPingTOSRealSender)$|^TestSmokeInfoAgainstPerl$"
go test -json -count=1 ./internal/smokeping ./internal/app ./internal/web ./cmd/smokeinfo -run "$selector" | tee "$output"
if grep -q '"Action":"skip"' "$output"; then
    printf 'A required native oracle was skipped; install its reported fixture/dependency.\n' >&2
    exit 1
fi
for required in TestConfigLinesAgainstPerlGrammar TestSlaveWithPerlMaster TestMasterWithPerlSender TestPerlConfigDataParserAgainstPerl TestPerlConfigDataParserStringsAgainstPerl TestFetchPerlSenderConfigAgainstPerl TestPerlMasterOverrideExtraction TestPerlFPing6ConfigAgainstPerl TestPerlRemoteAndNFSConfigAgainstPerl TestPerlDNSConfigAgainstPerl TestPerlAnotherDNSConfigAgainstPerl TestPerlAnotherSSHConfigAgainstPerl TestPerlSSHConfigAgainstPerl TestPerlTCPPingConfigAgainstPerl TestPerlTraceroutePingConfigAgainstPerl TestPerlParsedExampleConfigWire TestPerlParsedForkFamilyDefaults TestPerlMasterConfigWireContract TestPerlSenderConfigWireContract TestGoConfigWireBoundaries TestPresentationTimeAgainstPerl TestSmokeLossBackgroundAgainstPerl TestSmokeOverviewLimitAgainstRRD TestSmokeDetailLimitAgainstRRD TestSmokeDetailLogBoundsAgainstRRD TestSmokePingDynamicRealRuntime TestSmokePingReceiverRawLogs TestSmokePingStoppedStateMigration TestSmokePingArchivedPresentationWithoutReceiver TestSmokeHistoryStatisticsAgainstPerl TestBundledNativeExample; do
    if ! grep -q "\"Action\":\"pass\".*\"Test\":\"$required\"" "$output"; then
        printf 'Required oracle did not pass: %s\n' "$required" >&2
        exit 1
    fi
done
for required in TestPerlParsedForkBootstrap TestPerlAlternateHierarchyConstruction TestPerlAlternateHierarchyCollisionsAndUnknownNames TestPerlParsedAlternateHierarchies TestOverviewReplyDeviationAgainstPerl TestSmokeOverviewArchiveWidthAgainstPerl TestSmokeOverviewOlderArchiveAgainstPerl TestSmokeOverviewWidthUsesRealRRD TestSmokeDetailGraphStatisticsAgainstPerl TestSmokeCustomLossColorsAgainstPerl TestPerlSenderBootstrapRunsDistributedBinary TestPerlSenderBootstrapRejectedByGoReceiver TestPerlSenderResponseAndRetryContract TestPerlSenderExportReceiverRuntime TestPerlSenderExportStoppedRollback TestPerlExportRealSenderDurableReplay TestPerlExportFPing6RealSender TestPerlExportFPingSourceRealSender TestPerlExportFPingTOSRealSender TestSmokeInfoAgainstPerl; do
    if ! grep -q "\"Action\":\"pass\".*\"Test\":\"$required\"" "$output"; then
        printf 'Required oracle did not pass: %s\n' "$required" >&2
        exit 1
    fi
done
